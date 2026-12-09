package assets

import (
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"io"
	"io/fs"
	"strings"
	"sync"
	"time"
)

//go:embed all:web
var rawWebFS embed.FS

//go:embed all:agents
var rawAgentsFS embed.FS

var (
	agentChecksumMu sync.Mutex
	agentChecksums  = map[string]string{}
)

// WebFS returns the embedded compiled frontend directory when the binary was
// built with frontend assets staged in internal/assets/web.
func WebFS() (fs.FS, bool) {
	if _, err := fs.Stat(rawWebFS, "web/index.html"); err != nil {
		return nil, false
	}
	sub, err := fs.Sub(rawWebFS, "web")
	if err != nil {
		return nil, false
	}
	return sub, true
}

func hasAgentArtifact(fsys fs.FS, prefix, arch string) bool {
	base := prefix + "singbox-panel-agent-linux-" + arch
	if _, err := fs.Stat(fsys, base); err == nil {
		return true
	}
	if _, err := fs.Stat(fsys, base+".gz"); err == nil {
		return true
	}
	return false
}

// AgentsFS returns the embedded agent directory when both Linux agent binaries
// (raw or gzip-compressed) were staged in internal/assets/agents at build time.
func AgentsFS() (fs.FS, bool) {
	if !hasAgentArtifact(rawAgentsFS, "agents/", "amd64") {
		return nil, false
	}
	if !hasAgentArtifact(rawAgentsFS, "agents/", "arm64") {
		return nil, false
	}
	sub, err := fs.Sub(rawAgentsFS, "agents")
	if err != nil {
		return nil, false
	}
	return sub, true
}

type gzipAgentReader struct {
	gz   *gzip.Reader
	file fs.File
}

func (g *gzipAgentReader) Read(p []byte) (int, error) {
	return g.gz.Read(p)
}

func (g *gzipAgentReader) Close() error {
	gzErr := g.gz.Close()
	fErr := g.file.Close()
	if gzErr != nil {
		return gzErr
	}
	return fErr
}

func gzipUncompressedSize(f fs.File) int64 {
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		return -1
	}
	end, err := rs.Seek(0, io.SeekEnd)
	if err != nil || end < 18 {
		_, _ = rs.Seek(0, io.SeekStart)
		return -1
	}
	if _, err := rs.Seek(-4, io.SeekEnd); err != nil {
		_, _ = rs.Seek(0, io.SeekStart)
		return -1
	}
	var tail [4]byte
	if _, err := io.ReadFull(rs, tail[:]); err != nil {
		_, _ = rs.Seek(0, io.SeekStart)
		return -1
	}
	if _, err := rs.Seek(0, io.SeekStart); err != nil {
		return -1
	}
	return int64(binary.LittleEndian.Uint32(tail[:]))
}

// OpenAgentBinary opens the Linux agent binary for arch from fsys, transparently
// streaming decompression when stored as a .gz artifact. size is the uncompressed
// byte length (or -1 if unknown).
func OpenAgentBinary(fsys fs.FS, arch string) (io.ReadCloser, int64, time.Time, error) {
	name := "singbox-panel-agent-linux-" + arch
	if f, err := fsys.Open(name); err == nil {
		var mod time.Time
		size := int64(-1)
		if info, statErr := f.Stat(); statErr == nil {
			mod = info.ModTime()
			size = info.Size()
		}
		return f, size, mod, nil
	}
	f, err := fsys.Open(name + ".gz")
	if err != nil {
		return nil, -1, time.Time{}, err
	}
	var mod time.Time
	if info, statErr := f.Stat(); statErr == nil {
		mod = info.ModTime()
	}
	size := gzipUncompressedSize(f)
	gz, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		return nil, -1, time.Time{}, err
	}
	return &gzipAgentReader{gz: gz, file: f}, size, mod, nil
}

// AgentVersionFromFS reads the trimmed VERSION file from an agent filesystem.
func AgentVersionFromFS(fsys fs.FS) (string, bool) {
	if fsys == nil {
		return "", false
	}
	data, err := fs.ReadFile(fsys, "VERSION")
	if err != nil {
		return "", false
	}
	v := strings.TrimSpace(string(data))
	if v == "" {
		return "", false
	}
	return v, true
}

func readPrecomputedAgentChecksum(fsys fs.FS, arch string) (string, bool) {
	data, err := fs.ReadFile(fsys, "singbox-panel-agent-linux-"+arch+".sha256")
	if err != nil {
		return "", false
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return "", false
	}
	sum := strings.ToLower(fields[0])
	if len(sum) != 64 {
		return "", false
	}
	if _, err := hex.DecodeString(sum); err != nil {
		return "", false
	}
	return sum, true
}

// AgentChecksumFromFS returns the hex SHA-256 digest for arch in fsys.
// When a precomputed .sha256 sidecar is present, it is read without touching
// the embedded binary pages. For the built-in embedded FS, digests are cached
// for the lifetime of the process.
func AgentChecksumFromFS(fsys fs.FS, arch string, cacheable bool) (string, error) {
	if cacheable {
		agentChecksumMu.Lock()
		sum, ok := agentChecksums[arch]
		agentChecksumMu.Unlock()
		if ok {
			return sum, nil
		}
	}
	if sum, ok := readPrecomputedAgentChecksum(fsys, arch); ok {
		if cacheable {
			agentChecksumMu.Lock()
			agentChecksums[arch] = sum
			agentChecksumMu.Unlock()
		}
		return sum, nil
	}
	rc, _, _, err := OpenAgentBinary(fsys, arch)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if cacheable {
		agentChecksumMu.Lock()
		agentChecksums[arch] = sum
		agentChecksumMu.Unlock()
	}
	return sum, nil
}
