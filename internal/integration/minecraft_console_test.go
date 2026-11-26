package integration

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/server"
)

func TestRCONRefreshAndExternalStop(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	done := make(chan struct{})
	go serveMinecraftRCON(t, listener, done)

	root := t.TempDir()
	port := listener.Addr().(*net.TCPAddr).Port
	jar := "server.jar"
	saveLocalDefinition(t, root, localJavaDefinition(DriverID, &rootletinstance.JavaProcess{Mode: "jar", JVMArgs: []string{}, Jar: &jar}, []string{}), rootletinstance.LocalState{Java: &rootletinstance.JavaLocalState{Runtime: "auto"}})
	mustWrite(t, filepath.Join(root, "server.properties"), "enable-rcon=true\nrcon.password=secret\nrcon.port="+strconv.Itoa(port)+"\n")
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}

	manager.Refresh(context.Background())
	runtime := manager.Runtime()
	if runtime.Status != "online" || !runtime.RCON.Connected {
		t.Fatalf("RCON did not become ready: %+v", runtime)
	}
	if len(runtime.Players) != 2 || runtime.Players[0] != "Alex" || runtime.MaxPlayers != 20 {
		t.Fatalf("players were not refreshed: %+v", runtime)
	}

	if err := manager.Stop(context.Background()); err == nil || !strings.Contains(err.Error(), "not owned") {
		t.Fatalf("Stop() error = %v, want RCON-only ownership rejection", err)
	}
	settings := manager.rconSettings()
	if _, err := manager.executeRCON(context.Background(), settings, "stop"); err != nil {
		t.Fatalf("stop fake RCON server: %v", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("fake RCON server did not receive stop")
	}

	time.Sleep(1600 * time.Millisecond)
	manager.Refresh(context.Background())
	if manager.Runtime().Status != "offline" {
		t.Fatalf("status = %q, want offline", manager.Runtime().Status)
	}
}

func TestRCONRefreshIsDisabledForNonMinecraftKind(t *testing.T) {
	root := t.TempDir()
	saveLocalDefinition(t, root, localExecDefinition("bin/server", "stop"), rootletinstance.LocalState{})
	mustWrite(t, filepath.Join(root, "server.properties"), "enable-rcon=true\nrcon.password=secret\nrcon.port=1\n")
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	manager.Refresh(context.Background())
	if runtime := manager.Runtime(); runtime.Status != "offline" || runtime.RCON.Enabled || runtime.RCON.Connected {
		t.Fatalf("generic runtime unexpectedly probed Minecraft RCON: %+v", runtime)
	}
}

func serveMinecraftRCON(t *testing.T, listener net.Listener, done chan<- struct{}) {
	t.Helper()
	defer close(done)
	defer listener.Close()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		authID, _, password, err := readTestPacket(conn)
		if err != nil || password != "secret" {
			conn.Close()
			continue
		}
		_ = writeTestPacket(conn, authID, 2, "")
		for {
			commandID, _, command, err := readTestPacket(conn)
			if err != nil {
				conn.Close()
				break
			}
			switch command {
			case "list":
				_ = writeTestPacket(conn, commandID, 0, "There are 2 of a max of 20 players online: Alex, Steve")
			case "stop":
				_ = writeTestPacket(conn, commandID, 0, "Stopping the server")
				conn.Close()
				return
			default:
				_ = writeTestPacket(conn, commandID, 0, "unknown")
			}
		}
	}
}

func readTestPacket(reader io.Reader) (int32, int32, string, error) {
	var size int32
	if err := binary.Read(reader, binary.LittleEndian, &size); err != nil {
		return 0, 0, "", err
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(reader, data); err != nil {
		return 0, 0, "", err
	}
	return int32(binary.LittleEndian.Uint32(data[0:4])), int32(binary.LittleEndian.Uint32(data[4:8])), string(data[8 : len(data)-2]), nil
}

func writeTestPacket(writer io.Writer, id, packetType int32, body string) error {
	buffer := bytes.NewBuffer(nil)
	_ = binary.Write(buffer, binary.LittleEndian, int32(10+len(body)))
	_ = binary.Write(buffer, binary.LittleEndian, id)
	_ = binary.Write(buffer, binary.LittleEndian, packetType)
	buffer.WriteString(body)
	buffer.Write([]byte{0, 0})
	_, err := writer.Write(buffer.Bytes())
	return err
}
