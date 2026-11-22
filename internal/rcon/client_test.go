package rcon

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestExecuteAuthenticatesAndCollectsResponsePackets(t *testing.T) {
	address, closeServer := startTestServer(t, func(conn net.Conn) {
		auth, err := readPacket(conn)
		if err != nil {
			t.Errorf("read auth packet: %v", err)
			return
		}
		if auth.packetType != packetTypeAuth || auth.body != "secret" {
			t.Errorf("auth packet = %+v", auth)
			return
		}
		_ = writePacket(conn, auth.id, packetTypeResponse, "")
		_ = writePacket(conn, auth.id, packetTypeCommand, "")

		command, err := readPacket(conn)
		if err != nil {
			t.Errorf("read command packet: %v", err)
			return
		}
		if command.packetType != packetTypeCommand || command.body != "list" {
			t.Errorf("command packet = %+v", command)
			return
		}
		_ = writePacket(conn, command.id, packetTypeResponse, "There are 2 of a max of 20 players online: ")
		_ = writePacket(conn, command.id, packetTypeResponse, "Alex, Steve")
	})
	defer closeServer()

	client := Client{Timeout: time.Second, IdleTimeout: 20 * time.Millisecond}
	response, err := client.Execute(context.Background(), address, "secret", "list")
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	want := "There are 2 of a max of 20 players online: Alex, Steve"
	if response != want {
		t.Fatalf("Execute() = %q, want %q", response, want)
	}
}

func TestExecuteRejectsBadPassword(t *testing.T) {
	address, closeServer := startTestServer(t, func(conn net.Conn) {
		_, err := readPacket(conn)
		if err != nil {
			t.Errorf("read auth packet: %v", err)
			return
		}
		_ = writePacket(conn, -1, packetTypeCommand, "")
	})
	defer closeServer()

	client := Client{Timeout: time.Second}
	_, err := client.Execute(context.Background(), address, "wrong", "list")
	if !errors.Is(err, ErrAuthentication) {
		t.Fatalf("Execute() error = %v, want ErrAuthentication", err)
	}
}

func startTestServer(t *testing.T, handler func(net.Conn)) (string, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		handler(conn)
	}()
	return listener.Addr().String(), func() {
		listener.Close()
		<-done
	}
}
