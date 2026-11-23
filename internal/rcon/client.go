package rcon

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const (
	packetTypeResponse = int32(0)
	packetTypeCommand  = int32(2)
	packetTypeAuth     = int32(3)
	maxPacketSize      = 4 * 1024 * 1024
	maxResponseSize    = 4 * 1024 * 1024
)

var ErrAuthentication = errors.New("rcon authentication failed")

type Client struct {
	Timeout     time.Duration
	IdleTimeout time.Duration

	mu       sync.Mutex
	conn     net.Conn
	address  string
	password string
	nextID   int32
}

func (c *Client) Execute(ctx context.Context, address, password, command string) (string, error) {
	if command == "" {
		return "", errors.New("rcon command cannot be empty")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	idleTimeout := c.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = 100 * time.Millisecond
	}

	conn, err := c.connect(ctx, address, password, timeout)
	if err != nil {
		return "", err
	}
	if err := setDeadline(ctx, conn, timeout); err != nil {
		c.closeLocked()
		return "", err
	}

	commandID := c.requestID()
	if err := writePacket(conn, commandID, packetTypeCommand, command); err != nil {
		c.closeLocked()
		return "", fmt.Errorf("send rcon command: %w", err)
	}

	packet, err := readPacket(conn)
	if err != nil {
		c.closeLocked()
		return "", fmt.Errorf("read rcon response: %w", err)
	}
	if packet.id != commandID || packet.packetType != packetTypeResponse {
		c.closeLocked()
		return "", fmt.Errorf("unexpected rcon response id=%d type=%d", packet.id, packet.packetType)
	}

	var response bytes.Buffer
	response.WriteString(packet.body)
	for response.Len() < maxResponseSize {
		if err := conn.SetReadDeadline(time.Now().Add(idleTimeout)); err != nil {
			c.closeLocked()
			return response.String(), fmt.Errorf("set rcon idle deadline: %w", err)
		}
		packet, err = readPacket(conn)
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				return response.String(), nil
			}
			if errors.Is(err, io.EOF) {
				c.closeLocked()
				return response.String(), nil
			}
			c.closeLocked()
			return response.String(), fmt.Errorf("read additional rcon response: %w", err)
		}
		if packet.id == commandID && packet.packetType == packetTypeResponse {
			response.WriteString(packet.body)
		}
	}
	c.closeLocked()
	return response.String(), errors.New("rcon response exceeded size limit")
}

func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeLocked()
}

func (c *Client) connect(ctx context.Context, address, password string, timeout time.Duration) (net.Conn, error) {
	if c.conn != nil && c.address == address && c.password == password {
		return c.conn, nil
	}
	_ = c.closeLocked()

	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("connect to rcon: %w", err)
	}
	if err := setDeadline(ctx, conn, timeout); err != nil {
		conn.Close()
		return nil, err
	}

	authID := c.requestID()
	if err := writePacket(conn, authID, packetTypeAuth, password); err != nil {
		conn.Close()
		return nil, fmt.Errorf("send rcon authentication: %w", err)
	}
	if err := authenticate(conn, authID); err != nil {
		conn.Close()
		return nil, err
	}
	c.conn = conn
	c.address = address
	c.password = password
	return conn, nil
}

func (c *Client) requestID() int32 {
	c.nextID++
	if c.nextID <= 0 {
		c.nextID = 1
	}
	return c.nextID
}

func (c *Client) closeLocked() error {
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	c.address = ""
	c.password = ""
	return err
}

func authenticate(conn net.Conn, authID int32) error {
	for range 2 {
		packet, err := readPacket(conn)
		if err != nil {
			return fmt.Errorf("read rcon authentication: %w", err)
		}
		if packet.id == -1 {
			return ErrAuthentication
		}
		if packet.packetType == packetTypeCommand {
			if packet.id != authID {
				return errors.New("rcon authentication returned an unexpected request id")
			}
			return nil
		}
		if packet.packetType != packetTypeResponse {
			return fmt.Errorf("unexpected rcon authentication packet type %d", packet.packetType)
		}
	}
	return errors.New("rcon authentication response was not received")
}

func setDeadline(ctx context.Context, conn net.Conn, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return fmt.Errorf("set rcon deadline: %w", err)
	}
	return nil
}

type packet struct {
	id         int32
	packetType int32
	body       string
}

func writePacket(writer io.Writer, id, packetType int32, body string) error {
	payload := []byte(body)
	size := int32(10 + len(payload))
	buffer := bytes.NewBuffer(make([]byte, 0, size+4))
	_ = binary.Write(buffer, binary.LittleEndian, size)
	_ = binary.Write(buffer, binary.LittleEndian, id)
	_ = binary.Write(buffer, binary.LittleEndian, packetType)
	buffer.Write(payload)
	buffer.Write([]byte{0, 0})
	_, err := writer.Write(buffer.Bytes())
	return err
}

func readPacket(reader io.Reader) (packet, error) {
	var size int32
	if err := binary.Read(reader, binary.LittleEndian, &size); err != nil {
		return packet{}, err
	}
	if size < 10 || size > maxPacketSize {
		return packet{}, fmt.Errorf("invalid rcon packet size %d", size)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(reader, data); err != nil {
		return packet{}, err
	}
	if data[len(data)-2] != 0 || data[len(data)-1] != 0 {
		return packet{}, errors.New("invalid rcon packet padding")
	}
	return packet{
		id:         int32(binary.LittleEndian.Uint32(data[0:4])),
		packetType: int32(binary.LittleEndian.Uint32(data[4:8])),
		body:       string(data[8 : len(data)-2]),
	}, nil
}
