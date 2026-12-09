// Package config holds persisted application settings.
package config

import (
	"os"
	"path/filepath"
)

// Dir is where RemoteDesk keeps its per-user files.
func Dir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return "."
	}
	return filepath.Join(base, "RemoteDesk")
}

// LogPath is the log file both roles write to. A GUI build has no console on
// Windows, so logging to a file is the only way to debug a machine that is not
// attached to a debugger.
func LogPath() string {
	return filepath.Join(Dir(), "remotedesk.log")
}

// Config is the on-disk application configuration.
type Config struct {
	// DeviceName is advertised to peers.
	DeviceName string `json:"deviceName"`
	// ListenAddr is the host bind address (port 5900 by default).
	ListenAddr string `json:"listenAddr"`
	// Port is the TCP port used for both listening and default dialing.
	Port int `json:"port"`
	// PairingCode is the current code required to connect.
	PairingCode string `json:"pairingCode"`
	// RequireApproval asks the host user to approve each connection.
	RequireApproval bool `json:"requireApproval"`
	// Allowlist holds allowed peer IPs (empty = allow all on the LAN).
	Allowlist []string `json:"allowlist"`
}

// Default returns sensible LAN defaults.
func Default() Config {
	return Config{
		DeviceName:      "RemoteDesk",
		ListenAddr:      "0.0.0.0",
		Port:            5900,
		RequireApproval: true,
	}
}
