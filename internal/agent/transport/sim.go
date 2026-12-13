package transport

import (
	"io"

	"github.com/f0rmatting/haobot/internal/agent/simmodem"
)

// KindSim selects the simulated modem named by Config.Device.
const KindSim = "sim"

func openSim(cfg Config) (io.ReadWriteCloser, error) {
	return simmodem.Default.Open(cfg.Device)
}

func openSimAudio(cfg Config) (io.ReadWriteCloser, error) {
	return simmodem.Default.OpenAudio(cfg.Device)
}

func discoverSim() []Config {
	var configs []Config
	for _, name := range simmodem.Default.Names() {
		configs = append(configs, Config{Kind: KindSim, Device: name, Model: "EC20"})
	}
	return configs
}
