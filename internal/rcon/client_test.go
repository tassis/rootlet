package rcon

import (
	"context"
	"errors"
	"net"
	"sync"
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

func TestExecuteReusesAuthenticatedConnection(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		_ = listener.Close()
		defer conn.Close()
		auth, err := readPacket(conn)
		if err != nil {
			t.Errorf("read auth packet: %v", err)
			return
		}
		_ = writePacket(conn, auth.id, packetTypeCommand, "")
		for index, want := range []string{"list", "say hello"} {
			command, err := readPacket(conn)
			if err != nil {
				t.Errorf("read command %d: %v", index, err)
				return
			}
			if command.packetType != packetTypeCommand || command.body != want {
				t.Errorf("command %d = %+v, want %q", index, command, want)
				return
			}
			_ = writePacket(conn, command.id, packetTypeResponse, want+" response")
		}
	}()

	client := Client{Timeout: time.Second, IdleTimeout: 20 * time.Millisecond}
	for _, command := range []string{"list", "say hello"} {
		response, err := client.Execute(context.Background(), listener.Addr().String(), "secret", command)
		if err != nil {
			t.Fatalf("Execute(%q) error = %v", command, err)
		}
		if response != command+" response" {
			t.Fatalf("Execute(%q) = %q", command, response)
		}
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("persistent RCON server did not finish")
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

func TestClientCancelledWaiterDoesNotWaitForOrCancelActiveCommand(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	address, closeServer := startTestServer(t, func(conn net.Conn) {
		auth, _ := readPacket(conn)
		_ = writePacket(conn, auth.id, packetTypeCommand, "")
		command, err := readPacket(conn)
		if err != nil {
			return
		}
		close(entered)
		<-release
		_ = writePacket(conn, command.id, packetTypeResponse, "active command survived")
	})
	defer closeServer()
	defer finish()
	client := &Client{Timeout: time.Second}
	active := make(chan error, 1)
	go func() {
		response, err := client.Execute(context.Background(), address, "secret", "list")
		if err == nil && response != "active command survived" {
			err = errors.New("active command response lost")
		}
		active <- err
	}()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	waiter := make(chan error, 1)
	go func() { _, err := client.Execute(ctx, address, "secret", "say never sent"); waiter <- err }()
	cancel()
	select {
	case err := <-waiter:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled waiter error = %v", err)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("cancelled waiter remained blocked behind the active command")
	}
	finish()
	if err := <-active; err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
}

func TestClientCancellationInterruptsAuthentication(t *testing.T) {
	entered := make(chan struct{})
	address, closeServer := startTestServer(t, func(conn net.Conn) {
		_, _ = readPacket(conn)
		close(entered)
		_, _ = conn.Read(make([]byte, 1))
	})
	defer closeServer()
	client := &Client{Timeout: 5 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := client.Execute(ctx, address, "secret", "list"); done <- err }()
	<-entered
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled authentication error = %v", err)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("context cancellation did not interrupt authentication")
	}
	_ = client.Close()
}

func TestClientResponsePacketsCannotExtendTotalDeadline(t *testing.T) {
	address, closeServer := startTestServer(t, func(conn net.Conn) {
		auth, _ := readPacket(conn)
		_ = writePacket(conn, auth.id, packetTypeCommand, "")
		command, err := readPacket(conn)
		if err != nil {
			return
		}
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		stop := time.NewTimer(350 * time.Millisecond)
		defer stop.Stop()
		for {
			select {
			case <-stop.C:
				return
			case <-ticker.C:
				if writePacket(conn, command.id, packetTypeResponse, "chunk") != nil {
					return
				}
			}
		}
	})
	defer closeServer()
	client := &Client{Timeout: 60 * time.Millisecond, IdleTimeout: 20 * time.Millisecond}
	// The outer deadline bounds the baseline failure instead of hanging the test.
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := client.Execute(ctx, address, "secret", "list")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) >= 250*time.Millisecond {
		t.Fatalf("packets extended operation deadline: elapsed=%s error=%v", time.Since(started), err)
	}
	_ = client.Close()
}

func TestClientLatePreviousReplyDoesNotPoisonNextCommand(t *testing.T) {
	address, closeServer := startTestServer(t, func(conn net.Conn) {
		auth, err := readPacket(conn)
		if err != nil {
			return
		}
		_ = writePacket(conn, auth.id, packetTypeCommand, "")
		first, err := readPacket(conn)
		if err != nil {
			return
		}
		_ = writePacket(conn, first.id, packetTypeResponse, "first response")
		// Reading command two proves command one's idle boundary already passed.
		second, err := readPacket(conn)
		if err != nil {
			t.Errorf("persistent connection lost: %v", err)
			return
		}
		_ = writePacket(conn, first.id, packetTypeResponse, "late first fragment")
		_ = writePacket(conn, second.id, packetTypeResponse, "second response")
		_ = writePacket(conn, first.id, packetTypeResponse, "late fragment during second collection")
	})
	defer closeServer()
	client := &Client{Timeout: time.Second, IdleTimeout: 10 * time.Millisecond}
	defer client.Close()
	for _, command := range []string{"first", "second"} {
		response, err := client.Execute(context.Background(), address, "secret", command)
		if err != nil || response != command+" response" {
			t.Fatalf("%s response=%q error=%v", command, response, err)
		}
	}
}

func TestClientRejectsInvalidLaterResponsePackets(t *testing.T) {
	for _, invalid := range []string{"future-id", "wrong-type", "negative-id"} {
		t.Run(invalid, func(t *testing.T) {
			address, closeServer := startTestServer(t, func(conn net.Conn) {
				auth, err := readPacket(conn)
				if err != nil {
					return
				}
				_ = writePacket(conn, auth.id, packetTypeCommand, "")
				command, err := readPacket(conn)
				if err != nil {
					return
				}
				_ = writePacket(conn, command.id, packetTypeResponse, "valid initial fragment")
				id, kind := command.id, int32(packetTypeResponse)
				switch invalid {
				case "future-id":
					id++
				case "wrong-type":
					kind = packetTypeCommand
				case "negative-id":
					id = -1
				}
				_ = writePacket(conn, id, kind, "invalid later fragment")
			})
			defer closeServer()
			client := &Client{Timeout: time.Second}
			defer client.Close()
			if response, err := client.Execute(context.Background(), address, "secret", "list"); err == nil {
				t.Fatalf("accepted %s after a valid first fragment: %q", invalid, response)
			}
		})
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
