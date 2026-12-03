package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

// ReadConfig reads the official config file and extracts an inbound summary.
// exists is false when no config is present. This lets the panel discover an
// existing sing-box installation and view its parameters before adopting it.
func ReadConfig() (raw []byte, briefs []protocol.InboundBrief, exists bool) {
	raw, briefs, exists, err := readConfig()
	if err != nil {
		return nil, nil, false
	}
	return raw, briefs, exists
}

func readConfig() (raw []byte, briefs []protocol.InboundBrief, exists bool, err error) {
	return readConfigAt(ConfigFile)
}

func readConfigAt(path string) (raw []byte, briefs []protocol.InboundBrief, exists bool, err error) {
	data, err := readConfigFileAt(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, false, nil
		}
		return nil, nil, false, err
	}
	return data, parseInboundBriefs(data), true, nil
}

func readConfigFile() ([]byte, error) {
	return readConfigFileAt(ConfigFile)
}

func readConfigFileAt(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxConfigSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxConfigSize {
		return nil, fmt.Errorf("config exceeds %d-byte limit", maxConfigSize)
	}
	return data, nil
}

func parseInboundBriefs(data []byte) []protocol.InboundBrief {
	var cfg struct {
		Inbounds []struct {
			Tag        string `json:"tag"`
			Type       string `json:"type"`
			ListenPort int    `json:"listen_port"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil
	}
	out := make([]protocol.InboundBrief, 0, len(cfg.Inbounds))
	for _, ib := range cfg.Inbounds {
		out = append(out, protocol.InboundBrief{Tag: ib.Tag, Type: ib.Type, ListenPort: ib.ListenPort})
	}
	return out
}
