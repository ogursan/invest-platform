package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	HTTPAddr string
	DBPath   string
}

func Load() (Config, error) {
	cfg := Config{HTTPAddr: ":8080", DBPath: "./data/invest.db"}
	if value, ok := os.LookupEnv("HTTP_ADDR"); ok {
		cfg.HTTPAddr = value
	}
	if value, ok := os.LookupEnv("DB_PATH"); ok {
		cfg.DBPath = value
	}
	_, port, err := net.SplitHostPort(cfg.HTTPAddr)
	if err != nil || strings.TrimSpace(cfg.HTTPAddr) != cfg.HTTPAddr {
		return Config{}, fmt.Errorf("HTTP_ADDR must be a host:port address")
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return Config{}, fmt.Errorf("HTTP_ADDR port must be between 1 and 65535")
	}
	if strings.TrimSpace(cfg.DBPath) == "" || strings.ContainsRune(cfg.DBPath, '\x00') || cfg.DBPath == ":memory:" || strings.HasPrefix(cfg.DBPath, "file:") {
		return Config{}, fmt.Errorf("DB_PATH must be a non-empty filesystem path")
	}
	return cfg, nil
}
