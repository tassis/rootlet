package minecraft

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestParsePlayerList(t *testing.T) {
	tests := []struct {
		name     string
		response string
		players  []string
		count    int
		maximum  int
	}{
		{
			name:     "players online",
			response: "There are 2 of a max of 20 players online: Alex, Steve",
			players:  []string{"Alex", "Steve"},
			count:    2,
			maximum:  20,
		},
		{
			name:     "empty server",
			response: "There are 0 of a max of 12 players online:",
			players:  []string{},
			count:    0,
			maximum:  12,
		},
		{
			name:     "formatting codes",
			response: "§aThere are 1 of a max of 8 players online: §bBuilder",
			players:  []string{"Builder"},
			count:    1,
			maximum:  8,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			players, count, maximum, err := parsePlayerList(test.response)
			if err != nil {
				t.Fatalf("parsePlayerList() error = %v", err)
			}
			if count != test.count || maximum != test.maximum || len(players) != len(test.players) {
				t.Fatalf("parsePlayerList() = %v, %d, %d", players, count, maximum)
			}
			for index := range players {
				if players[index] != test.players[index] {
					t.Fatalf("players[%d] = %q, want %q", index, players[index], test.players[index])
				}
			}
		})
	}
}

func TestParsePlayerListRejectsUnknownResponse(t *testing.T) {
	if _, _, _, err := parsePlayerList("plugin replaced this command"); err == nil {
		t.Fatal("parsePlayerList() error = nil, want parse error")
	}
}

func TestRCONRefreshAndExternalStop(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	done := make(chan struct{})
	go serveMinecraftRCON(t, listener, done)

	root := t.TempDir()
	port := listener.Addr().(*net.TCPAddr).Port
	mustWrite(t, filepath.Join(root, "server.properties"), "enable-rcon=true\nrcon.password=secret\nrcon.port="+strconv.Itoa(port)+"\n")
	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}

	manager.Refresh(context.Background())
	snapshot := manager.Snapshot()
	if snapshot.Status != "online" || !snapshot.RCON.Connected {
		t.Fatalf("RCON did not become ready: %+v", snapshot)
	}
	if len(snapshot.Players) != 2 || snapshot.Players[0] != "Alex" || snapshot.MaxPlayers != 20 {
		t.Fatalf("players were not refreshed: %+v", snapshot)
	}

	manager.mu.Lock()
	manager.status = "stopping"
	manager.lastRCONCheck = time.Time{}
	manager.mu.Unlock()
	manager.Refresh(context.Background())
	if manager.Snapshot().Status != "stopping" {
		t.Fatalf("RCON refresh changed stopping status to %q", manager.Snapshot().Status)
	}
	manager.mu.Lock()
	manager.status = "online"
	manager.mu.Unlock()

	if err := manager.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("fake RCON server did not receive stop")
	}

	manager.mu.Lock()
	manager.lastRCONCheck = time.Time{}
	manager.mu.Unlock()
	manager.Refresh(context.Background())
	if manager.Snapshot().Status != "offline" {
		t.Fatalf("status = %q, want offline", manager.Snapshot().Status)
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
		commandID, _, command, err := readTestPacket(conn)
		if err != nil {
			conn.Close()
			continue
		}
		switch command {
		case "list":
			_ = writeTestPacket(conn, commandID, 0, "There are 2 of a max of 20 players online: Alex, Steve")
			conn.Close()
		case "stop":
			_ = writeTestPacket(conn, commandID, 0, "Stopping the server")
			conn.Close()
			return
		default:
			_ = writeTestPacket(conn, commandID, 0, "unknown")
			conn.Close()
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
