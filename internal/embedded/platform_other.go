//go:build !unix

package embedded

import (
	"os"
	"os/exec"
	"os/signal"
)

func processCredentials(uid, gid int) interface{} { return nil }

func signalChannel() (chan os.Signal, func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	return ch, func() { signal.Stop(ch) }
}

func setUmask(mask int) {}

func chownPath(path string, uid, gid int) error { return os.ErrPermission }

func signalTerminate(process *os.Process) error { return process.Kill() }

func forceKill(process *os.Process) error { return process.Kill() }

func setSysProcAttr(cmd *exec.Cmd, attr interface{}) {}

func buildCommand(command string, args []string, env []string, uid, gid int) *exec.Cmd {
	cmd := exec.Command(command, args...)
	cmd.Env = env
	return cmd
}
