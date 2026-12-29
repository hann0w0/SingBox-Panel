package agent

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	maxStreamLogLineBytes = 256 * 1024
	maxLogStderrBytes     = 4096
)

type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if remain := b.max - b.buf.Len(); remain > 0 {
		if len(p) > remain {
			b.buf.Write(p[:remain])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

// logStreamer manages one continuous native log follower per Agent session. The
// panel starts/stops it via CmdStreamLogs; each line is pushed as an EvtLog
// event so the UI can display a live tail without polling.
type logStreamer struct {
	operationMu sync.Mutex
	mu          sync.Mutex
	cancel      context.CancelFunc
	running     bool
	generation  uint64
	done        chan struct{}
	command     func(context.Context, int) (*exec.Cmd, error)
	filePath    func() (string, bool)
}

func newLogStreamer() *logStreamer {
	return &logStreamer{
		command:  logStreamCommand,
		filePath: defaultLogStreamFilePath,
	}
}

func defaultLogStreamFilePath() (string, bool) {
	manager, err := currentServiceManager()
	if err != nil || manager.Kind() != serviceKindOpenRC {
		return "", false
	}
	return openRCLogPath(), true
}

func logStreamCommand(ctx context.Context, lines int) (*exec.Cmd, error) {
	manager, err := currentServiceManager()
	if err != nil {
		return nil, err
	}
	command, args := manager.LogCommand(lines, true)
	return exec.CommandContext(ctx, command, args...), nil
}

// start begins streaming sing-box logs. If already running, the previous stream
// is replaced. Each line is delivered to the provided callback in real time.
// The stream runs independently of the caller's context (which may have a
// short command timeout) and is stopped explicitly via stop() or on program exit.
func (ls *logStreamer) start(lines int, onLine func(string)) error {
	ls.operationMu.Lock()
	defer ls.operationMu.Unlock()

	ls.stopLocked()

	if lines <= 0 {
		lines = 200
	}
	if lines > maxLogLines {
		lines = maxLogLines
	}

	streamCtx, cancel := context.WithCancel(context.Background())

	// On OpenRC/Alpine, BusyBox tail lacks GNU -F (follow across rotation/truncation).
	// Use a pure-Go file follower unless a caller/test overrode ls.command.
	if ls.filePath != nil && ls.command == nil {
		if path, ok := ls.filePath(); ok {
			return ls.startFileLoop(streamCtx, cancel, path, lines, onLine)
		}
	}
	if ls.filePath != nil && isDefaultLogStreamCommand(ls.command) {
		if path, ok := ls.filePath(); ok {
			return ls.startFileLoop(streamCtx, cancel, path, lines, onLine)
		}
	}

	follower, err := ls.startFollower(streamCtx, lines)
	if err != nil {
		cancel()
		return err
	}

	done := make(chan struct{})
	ls.mu.Lock()
	generation := ls.generation
	ls.cancel = cancel
	ls.running = true
	ls.done = done
	ls.mu.Unlock()

	go func() {
		defer close(done)
		defer ls.finish(generation)
		defer cancel()
		ls.follow(streamCtx, follower, onLine)
	}()
	return nil
}

func isDefaultLogStreamCommand(fn func(context.Context, int) (*exec.Cmd, error)) bool {
	if fn == nil {
		return false
	}
	// Compare function pointers via formatting only as a lightweight check:
	// tests replace ls.command with a closure, never with logStreamCommand itself.
	return &fn != nil && reflectFuncPtr(fn) == reflectFuncPtr(logStreamCommand)
}

func (ls *logStreamer) startFileLoop(streamCtx context.Context, cancel context.CancelFunc, path string, lines int, onLine func(string)) error {
	done := make(chan struct{})
	ls.mu.Lock()
	generation := ls.generation
	ls.cancel = cancel
	ls.running = true
	ls.done = done
	ls.mu.Unlock()

	go func() {
		defer close(done)
		defer ls.finish(generation)
		defer cancel()
		followLogFile(streamCtx, path, lines, onLine)
	}()
	return nil
}

type logFollower struct {
	cmd    *exec.Cmd
	stdout io.ReadCloser
	stderr *limitedBuffer
	cancel context.CancelFunc
}

func (ls *logStreamer) startFollower(ctx context.Context, lines int) (*logFollower, error) {
	followerCtx, cancel := context.WithCancel(ctx)
	cmd, err := ls.command(followerCtx, lines)
	if err != nil {
		cancel()
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	stderr := &limitedBuffer{max: maxLogStderrBytes}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		_ = stdout.Close()
		return nil, err
	}
	return &logFollower{cmd: cmd, stdout: stdout, stderr: stderr, cancel: cancel}, nil
}

func (ls *logStreamer) follow(ctx context.Context, follower *logFollower, onLine func(string)) {
	backoff := minReconnectBackoff
	for {
		started := time.Now()
		stdout := follower.stdout
		closePipe := context.AfterFunc(ctx, func() { _ = stdout.Close() })
		readErr := readStreamLogLines(ctx, follower.stdout, onLine)
		closePipe()
		follower.cancel()
		waitErr := follower.cmd.Wait()
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) >= stableConnectionTime {
			backoff = minReconnectBackoff
		}
		err := waitErr
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			err = readErr
		}
		if err == nil {
			err = io.EOF
		}
		stderrText := ""
		if follower.stderr != nil {
			stderrText = follower.stderr.String()
		}
		for {
			if stderrText != "" {
				log.Printf("agent: log follower stopped: %v (stderr: %s); retry in %s", err, stderrText, backoff)
				stderrText = ""
			} else {
				log.Printf("agent: log follower stopped: %v; retry in %s", err, backoff)
			}
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff = followingReconnectBackoff(backoff, 0)
			if ctx.Err() != nil {
				return
			}
			follower, err = ls.startFollower(ctx, 0)
			if err == nil {
				break
			}
		}
	}
}

func readStreamLogLines(ctx context.Context, source io.Reader, onLine func(string)) error {
	reader := bufio.NewReaderSize(source, 64*1024)
	var line []byte
	truncated := false
	for {
		fragment, err := reader.ReadSlice('\n')
		if ctx.Err() != nil {
			return ctx.Err()
		}
		remaining := maxStreamLogLineBytes - len(line)
		line = append(line, fragment[:min(len(fragment), remaining)]...)
		truncated = truncated || len(fragment) > remaining
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if len(line) > 0 {
			if truncated {
				onLine(string(line) + " [log line truncated]")
			} else {
				onLine(strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r"))
			}
		}
		line = line[:0]
		truncated = false
		if err != nil {
			return err
		}
	}
}

// finish only clears state for the stream that is still current. A replaced
// follower goroutine can exit after its successor has started, and must not
// mark that newer stream as stopped.
func (ls *logStreamer) finish(generation uint64) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.generation != generation {
		return
	}
	ls.running = false
	ls.cancel = nil
}

// stop terminates the active log stream, if any.
func (ls *logStreamer) stop() {
	ls.operationMu.Lock()
	defer ls.operationMu.Unlock()
	ls.stopLocked()
}

func (ls *logStreamer) stopLocked() {
	ls.mu.Lock()
	ls.generation++
	cancel := ls.cancel
	done := ls.done
	ls.cancel = nil
	ls.done = nil
	ls.running = false
	ls.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func reflectFuncPtr(fn any) uintptr {
	if fn == nil {
		return 0
	}
	return reflect.ValueOf(fn).Pointer()
}

const (
	logFilePollInterval    = 250 * time.Millisecond
	maxInitialTailScanSize = 1 << 20 // 1 MiB
)

// followLogFile streams an OpenRC/Alpine log file in pure Go without relying
// on GNU tail -F (unavailable in BusyBox). It outputs the last `lines` lines,
// follows appends, handles copytruncate (size shrink), and reopens on rename.
func followLogFile(ctx context.Context, path string, lines int, onLine func(string)) {
	var (
		file      *os.File
		fileInfo  os.FileInfo
		offset    int64
		partial   []byte
		truncated bool
		initial   = true
	)
	defer func() {
		if file != nil {
			_ = file.Close()
		}
	}()

	emitLine := func(raw []byte, wasTrunc bool) {
		if wasTrunc {
			onLine(string(raw) + " [log line truncated]")
		} else {
			onLine(strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r"))
		}
	}

	openInitial := func() bool {
		f, err := os.Open(path)
		if err != nil {
			return false
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return false
		}
		if initial {
			initial = false
			if lines > 0 && info.Size() > 0 {
				start := info.Size() - maxInitialTailScanSize
				if start < 0 {
					start = 0
				}
				if _, err := f.Seek(start, io.SeekStart); err == nil {
					buf, _ := io.ReadAll(io.LimitReader(f, maxInitialTailScanSize))
					if start > 0 {
						if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
							buf = buf[idx+1:]
						}
					}
					all := bytes.Split(bytes.TrimSuffix(buf, []byte("\n")), []byte("\n"))
					if len(all) == 1 && len(all[0]) == 0 {
						all = nil
					}
					if len(all) > lines {
						all = all[len(all)-lines:]
					}
					for _, l := range all {
						if ctx.Err() != nil {
							_ = f.Close()
							return false
						}
						if len(l) > maxStreamLogLineBytes {
							emitLine(l[:maxStreamLogLineBytes], true)
						} else {
							emitLine(l, false)
						}
					}
				}
			}
			if pos, err := f.Seek(0, io.SeekEnd); err == nil {
				offset = pos
			} else {
				offset = info.Size()
			}
		} else {
			offset = 0
		}
		file = f
		fileInfo = info
		partial = partial[:0]
		truncated = false
		return true
	}

	readAvailable := func() {
		buf := make([]byte, 32*1024)
		for ctx.Err() == nil {
			n, err := file.Read(buf)
			if n > 0 {
				offset += int64(n)
				chunk := buf[:n]
				for len(chunk) > 0 {
					nl := bytes.IndexByte(chunk, '\n')
					if nl < 0 {
						rem := maxStreamLogLineBytes - len(partial)
						if rem > 0 {
							partial = append(partial, chunk[:min(len(chunk), rem)]...)
						}
						if len(chunk) > rem {
							truncated = true
						}
						break
					}
					part := chunk[:nl]
					rem := maxStreamLogLineBytes - len(partial)
					if rem > 0 {
						partial = append(partial, part[:min(len(part), rem)]...)
					}
					if len(part) > rem {
						truncated = true
					}
					emitLine(partial, truncated)
					partial = partial[:0]
					truncated = false
					chunk = chunk[nl+1:]
				}
			}
			if err != nil {
				break
			}
		}
	}

	ticker := time.NewTicker(logFilePollInterval)
	defer ticker.Stop()

	for ctx.Err() == nil {
		if file == nil {
			if !openInitial() {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
				continue
			}
		}
		readAvailable()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		// Check rotation (rename/recreate) or copytruncate (size < offset).
		pathInfo, pathErr := os.Stat(path)
		if pathErr != nil {
			_ = file.Close()
			file = nil
			fileInfo = nil
			continue
		}
		if fileInfo != nil && !os.SameFile(fileInfo, pathInfo) {
			readAvailable()
			_ = file.Close()
			file = nil
			fileInfo = nil
			continue
		}
		if curInfo, statErr := file.Stat(); statErr == nil && curInfo.Size() < offset {
			if _, seekErr := file.Seek(0, io.SeekStart); seekErr == nil {
				offset = 0
				partial = partial[:0]
				truncated = false
			}
		}
	}
}
