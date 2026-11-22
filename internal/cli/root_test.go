package cli

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVersionCommand(t *testing.T) {
	output := &bytes.Buffer{}
	command := NewRootCommand("1.2.3")
	command.SetOut(output)
	command.SetArgs([]string{"version"})

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if strings.TrimSpace(output.String()) != "1.2.3" {
		t.Fatalf("version output = %q", output.String())
	}
}

func TestRequireLoopbackAddress(t *testing.T) {
	for _, address := range []string{"127.0.0.1:9090", "localhost:9090", "[::1]:9090"} {
		if err := requireLoopbackAddress(address); err != nil {
			t.Fatalf("requireLoopbackAddress(%q) error = %v", address, err)
		}
	}
	for _, address := range []string{"0.0.0.0:9090", "192.0.2.1:9090"} {
		if err := requireLoopbackAddress(address); err == nil {
			t.Fatalf("requireLoopbackAddress(%q) error = nil", address)
		}
	}
}

func TestAllowedHostHandler(t *testing.T) {
	handler := allowedHostHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 9090})

	for _, test := range []struct {
		host string
		want int
	}{
		{host: "127.0.0.1:9090", want: http.StatusNoContent},
		{host: "localhost:9090", want: http.StatusNoContent},
		{host: "attacker.example:9090", want: http.StatusMisdirectedRequest},
	} {
		request := httptest.NewRequest(http.MethodGet, "http://"+test.host+"/", nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.want {
			t.Fatalf("Host %q status = %d, want %d", test.host, response.Code, test.want)
		}
	}
}

func TestServeReportsListenFailureBeforeReadyMessage(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	output := &bytes.Buffer{}
	command := NewRootCommand("test")
	command.SetOut(output)
	command.SetArgs([]string{"--root", t.TempDir(), "--listen", listener.Addr().String()})
	err = command.Execute()
	if err == nil || !strings.Contains(err.Error(), "address already in use") {
		t.Fatalf("Execute() error = %v, want address already in use", err)
	}
	if strings.Contains(output.String(), "Open http://") {
		t.Fatalf("ready message printed before listen succeeded: %q", output.String())
	}
}
