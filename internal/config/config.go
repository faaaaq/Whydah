// Package config mirrors the environment-driven server configuration used by
// the TypeScript server so the Go binary can run against the same deployments.
package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// DB identifies the database driver and connection string.
type DB struct {
	Driver string
	URL    string
}

// Database drivers supported by the Go binary.
const (
	DBDriverSQLite   = "sqlite"
	DBDriverPostgres = "postgres"
)

// Config is the subset of server configuration needed by the Go binary.
type Config struct {
	Host            string
	Port            int
	DataDir         string
	ConfigDir       string
	DB              DB
	LogLevel        string
	StorageDir      string
	StaticDir       string
	CookieDomain    string
	SecureCookies   bool
	FFmpegPath      string
	FFprobePath     string
	MkvpropeditPath string
	MkvmergePath    string
	MkvextractPath  string
	SecretKey       string
	VPNIsolated     bool
	VPNEmbedded     bool
	VPNSidecarURL   string
	VPNSidecarKey   string
	VPNControlURL   string
	VPNControlKey   string
}

var postgresURL = regexp.MustCompile(`^postgres(ql)?://`)

// Load reads the same environment variables as the Node server.
func Load() Config {
	return FromEnv(os.Environ())
}

// FromEnv builds Config from KEY=VALUE environment entries.
func FromEnv(environ []string) Config {
	values := make(map[string]string, len(environ))
	for _, entry := range environ {
		key, value, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		values[key] = value
	}
	return FromValues(values)
}

// FromValues builds Config from a map, useful in tests.
func FromValues(values map[string]string) Config {
	dataDir := value(values, "WHYDAH_DATA_DIR", defaultDataDir())
	configDir := value(values, "WHYDAH_CONFIG_DIR", dataDir)
	dbURL := value(values, "WHYDAH_DB_URL", filepath.Join(dataDir, "whydah.db"))
	driver := "sqlite"
	if values["WHYDAH_DB_DRIVER"] == "postgres" || postgresURL.MatchString(dbURL) {
		driver = "postgres"
	}
	port := 8787
	if parsed, err := strconv.Atoi(value(values, "WHYDAH_PORT", "")); err == nil && parsed > 0 && parsed < 65536 {
		port = parsed
	}
	return Config{
		Host:            value(values, "WHYDAH_HOST", "0.0.0.0"),
		Port:            port,
		DataDir:         dataDir,
		ConfigDir:       configDir,
		DB:              DB{Driver: driver, URL: dbURL},
		LogLevel:        value(values, "WHYDAH_LOG_LEVEL", "info"),
		StorageDir:      value(values, "WHYDAH_STORAGE_DIR", "/storage"),
		StaticDir:       values["WHYDAH_STATIC_DIR"],
		CookieDomain:    values["WHYDAH_COOKIE_DOMAIN"],
		SecureCookies:   values["WHYDAH_SECURE_COOKIES"] == "1",
		FFmpegPath:      firstNonEmpty(values["WHYDAH_FFMPEG_PATH"], values["FFMPEG_PATH"], "ffmpeg"),
		FFprobePath:     firstNonEmpty(values["FFPROBE_PATH"], "ffprobe"),
		MkvpropeditPath: firstNonEmpty(values["WHYDAH_MKVPROPEDIT_PATH"], "mkvpropedit"),
		MkvmergePath:    firstNonEmpty(values["WHYDAH_MKVMERGE_PATH"], "mkvmerge"),
		MkvextractPath:  firstNonEmpty(values["WHYDAH_MKVEXTRACT_PATH"], "mkvextract"),
		SecretKey:       values["WHYDAH_SECRET_KEY"],
		VPNIsolated:     values["WHYDAH_VPN_ISOLATED"] == "1" || values["WHYDAH_VPN_ISOLATED"] == "true",
		VPNEmbedded:     values["WHYDAH_VPN_EMBEDDED"] == "1",
		VPNSidecarURL:   values["WHYDAH_VPN_SIDECAR_URL"],
		VPNSidecarKey:   values["WHYDAH_VPN_SIDECAR_KEY"],
		VPNControlURL:   values["WHYDAH_VPN_CONTROL_URL"],
		VPNControlKey:   values["WHYDAH_VPN_CONTROL_TOKEN"],
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func value(values map[string]string, key, fallback string) string {
	if value := values[key]; value != "" {
		return value
	}
	return fallback
}

func defaultDataDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".whydah")
	}
	return ".whydah"
}
