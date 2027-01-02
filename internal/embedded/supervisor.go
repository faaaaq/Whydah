package embedded

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type childProcess struct {
	cmd  *exec.Cmd
	name string
}

type supervisor struct {
	identity        Identity
	configDir       string
	storageDir      string
	downloadsDir    string
	qbtProfile      string
	qbtConf         string
	sabIni          string
	sabAPIKeyFile   string
	embeddedEnabled bool
	vpnEnabled      bool
	logger          *log.Logger

	mu           sync.Mutex
	children     map[string]*childProcess
	restarts     map[string]int
	shuttingDown atomic.Bool
	exitCh       chan int
}

var sabAPIKeyPattern = regexp.MustCompile(`(?m)^api_key = `)

func moduleEnabled(requested, id string) bool {
	value := strings.ToLower(strings.TrimSpace(requested))
	if value == "" || value == "all" {
		return true
	}
	if value == "base" {
		return id == "core"
	}
	for _, part := range strings.Split(value, ",") {
		if strings.TrimSpace(part) == id {
			return true
		}
	}
	return false
}

func envMap() map[string]string {
	out := map[string]string{}
	for _, entry := range os.Environ() {
		if key, value, ok := strings.Cut(entry, "="); ok {
			out[key] = value
		}
	}
	return out
}

func mergedEnv(extra map[string]string) []string {
	values := envMap()
	for key, value := range extra {
		values[key] = value
	}
	out := make([]string, 0, len(values))
	for key, value := range values {
		out = append(out, key+"="+value)
	}
	return out
}

func (s *supervisor) logf(message string, extra map[string]any) {
	line := time.Now().UTC().Format("2006-01-02T15:04:05.000Z") + " [supervisor] " + message
	if extra != nil {
		encoded, _ := json.Marshal(extra)
		line += " " + string(encoded)
	}
	s.logger.Println(line)
}

func chownTree(path string, uid, gid int) {
	if err := chownPath(path, uid, gid); err != nil {
		return
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return
	}
	for _, entry := range entries {
		child := filepath.Join(path, entry.Name())
		if entry.IsDir() {
			chownTree(child, uid, gid)
		} else {
			_ = chownPath(child, uid, gid)
		}
	}
}

func chmodSafe(path string, mode fs.FileMode) { _ = os.Chmod(path, mode) }

func chownSafe(path string, uid, gid int) { _ = chownPath(path, uid, gid) }

func (s *supervisor) ensureDirs() {
	for _, dir := range []string{
		s.configDir, s.downloadsDir, filepath.Join(s.downloadsDir, "incomplete"),
		filepath.Join(s.downloadsDir, "complete"), filepath.Join(s.qbtProfile, "qBittorrent", "config"),
	} {
		_ = os.MkdirAll(dir, 0o755)
	}
	chownTree(s.qbtProfile, s.identity.QbtUID, s.identity.AppGID)
	_ = os.MkdirAll(filepath.Join(s.downloadsDir, "incomplete"), 0o755)
	_ = chownPath(s.downloadsDir, s.identity.AppUID, s.identity.AppGID)
	for _, entry := range []string{"incomplete", "complete"} {
		dir := filepath.Join(s.downloadsDir, entry)
		chownTree(dir, s.identity.AppUID, s.identity.AppGID)
		// qBittorrent (59991) and SABnzbd (59992) write here under different uids.
		_ = os.Chmod(dir, 0o777)
	}
	_ = os.Chmod(s.downloadsDir, 0o777)
}

func (s *supervisor) ensureAppOwnership() {
	if err := chownPath(s.configDir, s.identity.AppUID, s.identity.AppGID); err == nil {
		_ = os.Chmod(s.configDir, 0o775)
	}
	entries, err := os.ReadDir(s.configDir)
	if err != nil {
		return
	}
	appEntries := map[string]bool{".cache": true, "artwork": true, "backups": true, "secret.key": true}
	for _, entry := range entries {
		name := entry.Name()
		if name == "whydah.db" || strings.HasPrefix(name, "whydah.db-") || appEntries[name] {
			chownTree(filepath.Join(s.configDir, name), s.identity.AppUID, s.identity.AppGID)
		}
	}
}

func (s *supervisor) ensureStorageRoots() {
	_, storageErr := os.Stat(s.storageDir)
	storageExisted := storageErr == nil
	for _, name := range []string{"Movies", "TV", "Anime"} {
		dir := filepath.Join(s.storageDir, name)
		if _, err := os.Stat(dir); err == nil {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			continue
		}
		if err := chownPath(dir, s.identity.AppUID, s.identity.AppGID); err != nil {
			continue
		}
		_ = os.Chmod(dir, 0o775)
		s.logf("created standard root "+dir, map[string]any{"uid": s.identity.AppUID, "gid": s.identity.AppGID})
	}
	if !storageExisted {
		if err := chownPath(s.storageDir, s.identity.AppUID, s.identity.AppGID); err == nil {
			_ = os.Chmod(s.storageDir, 0o775)
		}
	}
}

func randomBytesHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return hex.EncodeToString(buf)
}

func (s *supervisor) ensureSabAPIKey() string {
	if value := os.Getenv("WHYDAH_SAB_API_KEY"); value != "" {
		return value
	}
	if data, err := os.ReadFile(s.sabAPIKeyFile); err == nil {
		return strings.TrimSpace(string(data))
	}
	key := randomBytesHex(16)
	_ = os.WriteFile(s.sabAPIKeyFile, []byte(key), 0o600)
	return key
}

func (s *supervisor) writeQbtConfig() {
	if _, err := os.Stat(s.qbtConf); err == nil {
		return
	}
	incomplete := filepath.Join(s.downloadsDir, "incomplete")
	conf := fmt.Sprintf(`[BitTorrent]
Session\DefaultSavePath=%s
Session\TempPath=%s
Session\TempPathEnabled=true
Session\Port=6881
Session\QueueingSystemEnabled=true
Session\StartPaused=false
Session\GlobalMaxSeedingMinutes=-1
Session\GlobalMaxRatio=-1

[LegalNotice]
Accepted=true

[Preferences]
WebUI\Address=127.0.0.1
WebUI\Port=8080
WebUI\LocalHostAuth=false
WebUI\CSRFProtection=true
WebUI\ClickjackingProtection=true
WebUI\MaxAuthenticationFailCount=5
Connection\PortRangeMin=6881
Downloads\SavePath=%s
Downloads\TempPath=%s
`, s.downloadsDir, incomplete, s.downloadsDir, incomplete)
	_ = os.WriteFile(s.qbtConf, []byte(conf), 0o600)
	s.logf("wrote qBittorrent config", nil)
}

func (s *supervisor) writeSabConfig(apiKey string) {
	if data, err := os.ReadFile(s.sabIni); err == nil {
		ini := string(data)
		if !sabAPIKeyPattern.MatchString(ini) {
			miscHeader := regexp.MustCompile(`(?m)^\[misc\]\n`)
			updated := miscHeader.ReplaceAllString(ini, "[misc]\napi_key = "+apiKey+"\n")
			_ = os.WriteFile(s.sabIni, []byte(updated), 0o600)
			s.logf("added missing SABnzbd API key", nil)
		}
		return
	}
	nzbKey := randomBytesHex(16)
	incomplete := filepath.Join(s.downloadsDir, "incomplete")
	complete := filepath.Join(s.downloadsDir, "complete")
	ini := fmt.Sprintf(`[misc]
api_key = %s
nzb_key = %s
host = 127.0.0.1
port = 8081
https_port =
web_dir = Glitter
web_color = auto
language = en
download_dir = %s
complete_dir = %s
complete_dir_temp = %s
host_whitelist = 127.0.0.1,localhost,whydah
permissions = 755
pre_check = 1
pause_on_post_processing = 0
enable_unrar = 1
enable_7zip = 1
enable_par_cleanup = 1
par_option = -t+
par2_multicore = 1
no_dupes = 1
autobrowser = 0
api_warnings = 0
username =
password =

[servers]

[categories]
[[*]]
name = *
order = 0
pp = 3
script = None
dir =

[sorting]
`, apiKey, nzbKey, incomplete, complete, complete)
	_ = os.WriteFile(s.sabIni, []byte(ini), 0o600)
	s.logf("wrote SABnzbd config", nil)
}

func (s *supervisor) startChild(name, command string, args []string, extraEnv map[string]string, uid, gid int) *exec.Cmd {
	cmd := exec.Command(command, args...)
	cmd.Env = mergedEnv(extraEnv)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if attr := processCredentials(uid, gid); attr != nil {
		setSysProcAttr(cmd, attr)
	}
	if err := cmd.Start(); err != nil {
		s.logf(name+" failed to start", map[string]any{"error": err.Error()})
		if name != "whydah" {
			s.scheduleRestart(name)
		}
		return nil
	}
	child := &childProcess{cmd: cmd, name: name}
	s.mu.Lock()
	s.children[name] = child
	s.mu.Unlock()
	go func() {
		err := cmd.Wait()
		code := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				code = 1
			}
		}
		s.mu.Lock()
		delete(s.children, name)
		s.mu.Unlock()
		if s.shuttingDown.Load() {
			return
		}
		s.logf(name+" exited", map[string]any{"code": code, "signal": nil})
		if name == "whydah" {
			exitCode := code
			if exitCode < 1 {
				exitCode = 1
			}
			select {
			case s.exitCh <- exitCode:
			default:
			}
			return
		}
		s.scheduleRestart(name)
	}()
	return cmd
}

func (s *supervisor) scheduleRestart(name string) {
	s.mu.Lock()
	attempt := s.restarts[name] + 1
	s.restarts[name] = attempt
	s.mu.Unlock()
	exponent := attempt
	if exponent > 5 {
		exponent = 5
	}
	delay := 2000 * (1 << exponent)
	if delay > 60_000 {
		delay = 60_000
	}
	s.logf(fmt.Sprintf("restarting %s in %dms", name, delay), nil)
	time.AfterFunc(time.Duration(delay)*time.Millisecond, func() {
		if !s.shuttingDown.Load() {
			s.launch(name)
		}
	})
}

func (s *supervisor) launch(name string) {
	switch name {
	case "qbittorrent":
		s.startChild("qbittorrent", "qbittorrent-nox",
			[]string{"--profile=" + s.qbtProfile, "--webui-port=8080"},
			nil, s.identity.QbtUID, s.identity.AppGID)
	case "sabnzbd":
		s.startChild("sabnzbd", "sabnzbdplus",
			[]string{"-f", s.sabIni, "-s", "127.0.0.1:8081", "-b", "0"},
			nil, s.identity.SabUID, s.identity.AppGID)
	default:
		exe, err := os.Executable()
		if err != nil {
			return
		}
		extra := map[string]string{}
		if s.embeddedEnabled {
			extra["WHYDAH_EMBEDDED_ENGINES"] = "1"
			extra["WHYDAH_SAB_API_KEY"] = s.ensureSabAPIKey()
		} else {
			extra["WHYDAH_EMBEDDED_ENGINES"] = "0"
		}
		if s.vpnEnabled {
			vpn := NewVPN()
			extra["WHYDAH_VPN_EMBEDDED"] = "1"
			extra["WHYDAH_VPN_CONTROL_URL"] = "http://127.0.0.1:8099"
			extra["WHYDAH_VPN_CONTROL_TOKEN"] = vpn.ControlToken()
		} else {
			extra["WHYDAH_VPN_EMBEDDED"] = "0"
		}
		s.startChild("whydah", exe, []string{"serve"}, extra, s.identity.AppUID, s.identity.AppGID)
	}
}

func (s *supervisor) shutdown(exitCode int) int {
	if s.shuttingDown.Swap(true) {
		return exitCode
	}
	s.logf("shutting down", nil)
	s.mu.Lock()
	children := make([]*childProcess, 0, len(s.children))
	for _, child := range s.children {
		children = append(children, child)
	}
	s.mu.Unlock()
	for _, child := range children {
		if child.cmd != nil && child.cmd.Process != nil {
			_ = signalTerminate(child.cmd.Process)
			s.logf("sent SIGTERM to "+child.name, nil)
		}
	}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		remaining := len(s.children)
		s.mu.Unlock()
		if remaining == 0 {
			return exitCode
		}
		time.Sleep(250 * time.Millisecond)
	}
	for _, child := range children {
		if child.cmd != nil && child.cmd.Process != nil {
			_ = forceKill(child.cmd.Process)
			s.logf("force-killed "+child.name, nil)
		}
	}
	return exitCode
}

// RunSupervisor runs the single-container supervisor and returns an exit code.
func RunSupervisor() int {
	env := envMap()
	identity, err := ResolveIdentity(env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[supervisor] %s\n", err.Error())
		return 1
	}
	_ = os.Setenv("WHYDAH_APP_UID", strconv.Itoa(identity.AppUID))
	_ = os.Setenv("WHYDAH_APP_GID", strconv.Itoa(identity.AppGID))
	configDir := os.Getenv("WHYDAH_DATA_DIR")
	if configDir == "" {
		configDir = "/config"
	}
	storageDir := os.Getenv("WHYDAH_STORAGE_DIR")
	if storageDir == "" {
		storageDir = "/storage"
	}
	requested := os.Getenv("WHYDAH_MODULES")
	embeddedEnabled := moduleEnabled(requested, "embedded-engines")
	vpnEnabled := moduleEnabled(requested, "vpn") && embeddedEnabled
	setUmask(0o002)
	sup := &supervisor{
		identity: identity, configDir: configDir, storageDir: storageDir,
		downloadsDir:    filepath.Join(storageDir, "downloads"),
		qbtProfile:      filepath.Join(configDir, "qbittorrent"),
		qbtConf:         filepath.Join(configDir, "qbittorrent", "qBittorrent", "config", "qBittorrent.conf"),
		sabIni:          filepath.Join(configDir, "sabnzbd.ini"),
		sabAPIKeyFile:   filepath.Join(configDir, "sab-api-key"),
		embeddedEnabled: embeddedEnabled, vpnEnabled: vpnEnabled,
		logger:   log.New(os.Stdout, "", 0),
		children: map[string]*childProcess{}, restarts: map[string]int{},
		exitCh: make(chan int, 1),
	}
	if embeddedEnabled {
		sup.ensureDirs()
		sabKey := sup.ensureSabAPIKey()
		sup.writeQbtConfig()
		sup.writeSabConfig(sabKey)
		chmodSafe(sup.sabAPIKeyFile, 0o600)
		chownSafe(sup.sabAPIKeyFile, sup.identity.SabUID, sup.identity.AppGID)
		chownSafe(sup.sabIni, sup.identity.SabUID, sup.identity.AppGID)
		chownSafe(sup.sabIni+".bak", sup.identity.SabUID, sup.identity.AppGID)
		for _, file := range []string{sup.sabAPIKeyFile, sup.sabIni, sup.sabIni + ".bak"} {
			chmodSafe(file, 0o640)
		}
		chownTree(filepath.Join(configDir, "admin"), sup.identity.SabUID, sup.identity.AppGID)
		chownTree(filepath.Join(configDir, "logs"), sup.identity.SabUID, sup.identity.AppGID)
		chownTree(sup.qbtProfile, sup.identity.QbtUID, sup.identity.AppGID)
	}
	sup.ensureAppOwnership()
	sup.ensureStorageRoots()
	if vpnEnabled {
		sup.logf("initializing VPN subsystem", nil)
		vpn := NewVPN()
		vpn.Initialize()
		if err := vpn.StartControlServer(); err != nil {
			sup.logf("could not start VPN control API", map[string]any{"error": err.Error()})
		}
	}
	if embeddedEnabled {
		sup.logf("starting engines and application", nil)
		sup.launch("qbittorrent")
		sup.launch("sabnzbd")
	} else {
		sup.logf("starting application", nil)
	}
	if embeddedEnabled {
		time.AfterFunc(2*time.Second, func() {
			if !sup.shuttingDown.Load() {
				sup.launch("whydah")
			}
		})
	} else {
		sup.launch("whydah")
	}
	signals, stopSignals := signalChannel()
	defer stopSignals()
	select {
	case code := <-sup.exitCh:
		return sup.shutdown(code)
	case <-signals:
		return sup.shutdown(0)
	}
}
