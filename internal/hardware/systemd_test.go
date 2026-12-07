package hardware

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

const testBusConfig = `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:dir=%DIR%</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`

// startTestBus runs a private dbus-daemon and returns its address.
func startTestBus(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("dbus-daemon not installed")
	}
	dir := t.TempDir()
	config := filepath.Join(dir, "bus.conf")
	if err := os.WriteFile(config, []byte(strings.ReplaceAll(testBusConfig, "%DIR%", dir)), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("dbus-daemon", "--config-file="+config, "--nofork", "--print-address=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	address, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("read bus address: %v", err)
	}
	return strings.TrimSpace(address)
}

// slowSystemd answers StartUnit late and, like systemd, resolves the caller's
// credentials only when it gets to the call.
type slowSystemd struct {
	conn    *dbus.Conn
	delay   time.Duration
	results chan error
}

func (s *slowSystemd) StartUnit(sender dbus.Sender, name, mode string) (dbus.ObjectPath, *dbus.Error) {
	time.Sleep(s.delay)
	var uid uint32
	err := s.conn.BusObject().Call("org.freedesktop.DBus.GetConnectionUnixUser", 0, string(sender)).Store(&uid)
	s.results <- err
	if err != nil {
		return "", dbus.MakeFailedError(err)
	}
	return "/org/freedesktop/systemd1/job/1", nil
}

// A daemon-reload holds systemd for several seconds at boot. A StartUnit that
// times out meanwhile must still reach systemd from a live sender, or systemd
// drops it and the unit never starts.
func TestTimedOutUnitCallStaysQueued(t *testing.T) {
	address := startTestBus(t)

	conn, err := dbus.Dial(address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.Auth(nil); err != nil {
		t.Fatal(err)
	}
	if err := conn.Hello(); err != nil {
		t.Fatal(err)
	}
	fake := &slowSystemd{conn: conn, delay: systemdCallTimeout + 500*time.Millisecond, results: make(chan error, 1)}
	if err := conn.Export(fake, systemdPath, systemdManager); err != nil {
		t.Fatal(err)
	}
	if reply, err := conn.RequestName(systemdDestination, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("request name: %v %v", reply, err)
	}

	client := &systemdClient{dial: func() (*dbus.Conn, error) { return dbus.Dial(address) }}
	defer client.Close()

	if err := client.SetUnitActive(DbcLinkUnit, true); err == nil {
		t.Fatal("expected the slow call to time out")
	}

	select {
	case err := <-fake.results:
		if err != nil {
			t.Fatalf("systemd could not resolve the caller when it reached the call: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("call never reached systemd")
	}
}
