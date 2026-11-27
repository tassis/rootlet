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
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/tassis/rootlet/internal/app"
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
	application, err := app.Open(root, version)
	if err != nil {
		return fmt.Errorf("initialize HTTP application: %w", err)
	}

	parent := command.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return listenApplication(command, ctx, application, listen, version)
}

func listenApplication(command *cobra.Command, ctx context.Context, application *app.Application, listen, version string) error {
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		cleanup, stop := context.WithTimeout(context.Background(), shutdownBudget)
		defer stop()
		return errors.Join(fmt.Errorf("listen on %s: %w", listen, err), application.Close(cleanup))
	}
	return serveApplication(command, ctx, application, listener, version)
}

const shutdownBudget = 10 * time.Second

func serveApplication(command *cobra.Command, ctx context.Context, application *app.Application, listener net.Listener, version string) error {
	defer listener.Close()
	if err := application.StartLiveUpdates(ctx); err != nil {
		cleanup, stop := context.WithTimeout(context.Background(), shutdownBudget)
		defer stop()
		return errors.Join(fmt.Errorf("start live updates: %w", err), application.Close(cleanup))
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: allowedHostHandler(application.Handler, listener.Addr())}

	errCh := make(chan error, 1)
	go func() {
		errCh <- server.Serve(listener)
	}()

	fmt.Fprintf(command.OutOrStdout(), "Rootlet %s is managing %s\n", version, application.Manager.Root())
	fmt.Fprintf(command.OutOrStdout(), "Open http://%s\n", listener.Addr())

	var serveErr error
	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr = fmt.Errorf("serve HTTP: %w", err)
		}
	case <-ctx.Done():
	}
	cleanup, stop := shutdownContext(command.Context())
	defer stop()
	return errors.Join(serveErr, shutdownApplication(cleanup, application, server))
}

func shutdownApplication(ctx context.Context, application *app.Application, server *http.Server) error {
	return shutdownApplicationWithin(ctx, application, server, shutdownBudget)
}

func shutdownApplicationWithin(ctx context.Context, application *app.Application, server *http.Server, httpBudget time.Duration) error {
	// Reserve the final fifth for cancellation/drain after a forced close,
	// instead of spending the entire budget waiting for graceful handlers.
	deadline := time.Now().Add(httpBudget)
	if outer, ok := ctx.Deadline(); ok && outer.Before(deadline) {
		deadline = outer
	}
	budget, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	grace, stopGrace := context.WithDeadline(budget, time.Now().Add(time.Until(deadline)*4/5))
	defer stopGrace()
	stopErr := application.StopLiveUpdates(budget)
	shutdownErr := server.Shutdown(grace)
	var forcedErr error
	if shutdownErr != nil {
		forcedErr = server.Close()
		shutdownErr = fmt.Errorf("graceful HTTP shutdown: %w", shutdownErr)
	}
	drainErr := application.Drain(budget)
	if drainErr != nil && ctx.Err() != nil {
		// The original deadline/cancellation already forced HTTP closed. Give
		// canceled handlers a bounded chance to finish before stopping a game
		// which one of those handlers may have just started.
		recovery, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		retryErr := application.Drain(recovery)
		stop()
		if retryErr == nil {
			return errors.Join(stopErr, shutdownErr, forcedErr, drainErr, application.Close(ctx))
		}
		drainErr = errors.Join(drainErr, retryErr)
	}
	if drainErr != nil {
		return errors.Join(stopErr, shutdownErr, forcedErr, drainErr)
	}
	// HTTP is quiescent; a late admitted Start has now published its handle.
	// Do not spend the game's configured stop grace out of HTTP's 10s budget.
	return errors.Join(stopErr, shutdownErr, forcedErr, application.Close(ctx))
}

// Signal/caller cancellation requests graceful cleanup rather than immediately
// canceling it. Preserve an explicit original deadline, including an expired one.
func shutdownContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		return context.Background(), func() {}
	}
	cleanup := context.WithoutCancel(parent)
	if deadline, ok := parent.Deadline(); ok {
		return context.WithDeadline(cleanup, deadline)
	}
	return cleanup, func() {}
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
