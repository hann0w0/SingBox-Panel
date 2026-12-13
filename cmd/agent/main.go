// Command agent is the SingBox Panel VPS-side daemon. It reverse-connects to the
// panel and manages the official sing-box on the host.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/hann0w0/singbox-panel/internal/services/agent"
)

// version is set via -ldflags "-X main.version=x.y.z".
var version = "v1.0.25"

func tuneAgentRuntimeMemory() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(40)
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(32 << 20)
	}
}

func main() {
	tuneAgentRuntimeMemory()
	var (
		urlFlag   = flag.String("url", "", "panel base URL, e.g. https://panel.example.com")
		tokenFlag = flag.String("token", "", "agent token (deprecated: exposes token in process listings; prefer --config or SINGBOX_PANEL_TOKEN)")
		confFlag  = flag.String("config", "/etc/singbox-panel-agent/agent.conf", "agent config file (KEY=VALUE)")
		insecure  = flag.Bool("insecure", false, "skip TLS verification (development environment only)")
		showVer   = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()

	if *showVer {
		fmt.Println("singbox-panel-agent", version)
		return
	}

	fileConf := readConfFile(*confFlag)

	panelURL := firstNonEmpty(*urlFlag, os.Getenv("SINGBOX_PANEL_URL"), fileConf["URL"])
	flagToken := strings.TrimSpace(*tokenFlag)
	warnDeprecatedTokenFlag(flagToken, log.Printf)
	envToken := strings.TrimSpace(os.Getenv("SINGBOX_PANEL_TOKEN"))
	_ = os.Unsetenv("SINGBOX_PANEL_TOKEN")
	_ = os.Unsetenv("GITHUB_TOKEN")
	token := firstNonEmpty(flagToken, envToken, fileConf["TOKEN"])
	insecureVal := *insecure || strings.EqualFold(fileConf["INSECURE"], "true") ||
		strings.EqualFold(os.Getenv("SINGBOX_PANEL_INSECURE"), "true")
	environment := strings.ToLower(firstNonEmpty(os.Getenv("SINGBOX_PANEL_ENV"), fileConf["ENVIRONMENT"]))

	if panelURL == "" || token == "" {
		log.Fatal("agent: missing panel URL or token (set --url/--token, env SINGBOX_PANEL_URL/SINGBOX_PANEL_TOKEN, or the config file)")
	}
	if err := agent.ValidatePanelURL(panelURL, insecureVal, environment); err != nil {
		log.Fatalf("agent: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Printf("singbox-panel-agent %s starting; panel=%s", version, panelURL)
	a := agent.New(agent.Config{
		PanelURL:     panelURL,
		Token:        token,
		Insecure:     insecureVal,
		AgentVersion: version,
	})
	a.Run(ctx)
	log.Println("singbox-panel-agent stopped")
}

func warnDeprecatedTokenFlag(flagToken string, warnf func(string, ...any)) {
	if strings.TrimSpace(flagToken) != "" {
		warnf("agent: warning: --token is deprecated and exposes the token in process listings; prefer --config (chmod 600) or SINGBOX_PANEL_TOKEN")
	}
}

func readConfFile(path string) map[string]string {
	return readConfFileWithWarn(path, log.Printf)
}

func readConfFileWithWarn(path string, warnf func(string, ...any)) map[string]string {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		if !os.IsNotExist(err) {
			warnf("agent: unable to read config file %s: %v", path, err)
		}
		return out
	}
	defer f.Close()
	if info, statErr := f.Stat(); statErr == nil {
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			warnf("agent: warning: config file %s has overly permissive permissions %04o (group/other accessible); recommend chmod 600 %s", path, perm, path)
		}
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.ToUpper(strings.TrimSpace(k))] = parseConfValue(v)
	}
	if err := sc.Err(); err != nil {
		warnf("agent: error scanning config file %s: %v", path, err)
	}
	return out
}

func parseConfValue(raw string) string {
	v := strings.TrimSpace(raw)
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		return v[1 : len(v)-1]
	}
	// Strip unquoted inline comments preceded by whitespace.
	for i := 0; i < len(v); i++ {
		if v[i] == '#' && (i == 0 || v[i-1] == ' ' || v[i-1] == '\t') {
			return strings.TrimSpace(v[:i])
		}
	}
	return v
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
