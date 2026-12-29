package litescreen

import (
	"runtime"
	"testing"
	"time"

	"github.com/lczyk/assert"
	"golang.org/x/sys/unix"
)

// A signal cuts a wait short, which must not pass for silence: the runtime
// sends itself plenty. Linux only, as it has to hit the waiting thread.
func TestDiscardInput_SignalIsNotSilence(t *testing.T) {
	in, pw := pipeInput(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	tid := unix.Gettid()
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		time.Sleep(discardQuiet / 4)
		unix.Tgkill(unix.Getpid(), tid, unix.SIGURG)
		time.Sleep(discardQuiet / 4)
		pw.WriteString("late")
	}()
	discardInput(in.fd)
	<-wrote
	_, err := in.read(make([]byte, 64))
	assert.Error(t, err, errNoData)
}
