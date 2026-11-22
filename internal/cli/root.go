package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/tassis/rootlet/internal/app"
	"github.com/tassis/rootlet/internal/minecraft"
)

func NewRootCommand(version string) *cobra.Command {
	var root string
	var listen string

	command := &cobra.Command{
		Use:           "rootlet",
		Short:         "Portable Minecraft server management GUI",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(command *cobra.Command, args []string) error {
			return serve(command, root, listen, version)
		},
	}
	command.Flags().StringVar(&root, "root", ".", "Minecraft server root directory")
	command.Flags().StringVar(&listen, "listen", "127.0.0.1:9090", "HTTP listen address")
	command.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print the Rootlet version",
		Args:  cobra.NoArgs,
		Run: func(command *cobra.Command, args []string) {
			fmt.Fprintln(command.OutOrStdout(), version)
		},
	})
	return command
}

func serve(command *cobra.Command, root, listen, version string) error {
	if err := requireLoopbackAddress(listen); err != nil {
		return err
	}
	manager, err := minecraft.NewManager(root)
	if err != nil {
		return fmt.Errorf("initialize server manager: %w", err)
	}

	handler, err := app.New(manager, version)
	if err != nil {
		return fmt.Errorf("initialize HTTP application: %w", err)
	}

	server := &http.Server{
		Addr:              listen,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", listen, err)
	}
	server.Handler = allowedHostHandler(handler, listener.Addr())

	errCh := make(chan error, 1)
	go func() {
		errCh <- server.Serve(listener)
	}()

	fmt.Fprintf(command.OutOrStdout(), "Rootlet %s is managing %s\n", version, manager.Root())
	fmt.Fprintf(command.OutOrStdout(), "Open http://%s\n", listener.Addr())

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve HTTP: %w", err)
		}
		return nil
	case <-ctx.Done():
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		return nil
	}
}

func requireLoopbackAddress(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("parse listen address: %w", err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return errors.New("Rootlet has no authentication yet; --listen must use a loopback address")
	}
	return nil
}

func allowedHostHandler(next http.Handler, address net.Addr) http.Handler {
	_, port, _ := net.SplitHostPort(address.String())
	allowed := map[string]struct{}{
		address.String():                    {},
		net.JoinHostPort("localhost", port): {},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := allowed[r.Host]; !ok {
			http.Error(w, "invalid Host header", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}
