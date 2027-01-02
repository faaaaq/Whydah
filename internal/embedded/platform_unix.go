//go:build unix

package embedded

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

func processCredentials(uid, gid int) *syscall.SysProcAttr {
	if uid <= 0 && gid <= 0 {
		return nil
	}
	return &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
}

func signalChannel() (chan os.Signal, func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
	return ch, func() { signal.Stop(ch) }
}

func setUmask(mask int) { syscall.Umask(mask) }

func chownPath(path string, uid, gid int) error {
	return os.Chown(path, uid, gid)
}

func signalTerminate(process *os.Process) error {
	return process.Signal(syscall.SIGTERM)
}

func forceKill(process *os.Process) error {
	return process.Kill()
}

func setSysProcAttr(cmd *exec.Cmd, attr interface{}) {
	if typed, ok := attr.(*syscall.SysProcAttr); ok {
		cmd.SysProcAttr = typed
	}
}

func buildCommand(command string, args []string, env []string, uid, gid int) *exec.Cmd {
	cmd := exec.Command(command, args...)
	cmd.Env = env
	cmd.SysProcAttr = processCredentials(uid, gid)
	return cmd
}
