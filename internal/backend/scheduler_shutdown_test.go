package backend

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestQueueControlCancellationClosesStalledPrivateConnection(t *testing.T) {
	state, err := os.MkdirTemp(shortTempRoot(), "aq-rpc-cancel-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	// The safety check covers the socket directory and its parent, the state directory.
	if err := privateDirectory(state); err != nil {
		t.Fatal(err)
	}
	if err := privateDirectory(filepath.Join(state, "run")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := &Gate{State: state, controlContext: ctx}
	listener, err := net.Listen("unix", queueSocket(g))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := setTestMode(queueSocket(g), 0600); err != nil {
		t.Fatal(err)
	}
	received, serverDone := make(chan struct{}), make(chan struct{})
	var serverError error
	go func() {
		defer close(serverDone)
		connection, err := listener.Accept()
		if err != nil {
			serverError = err
			return
		}
		defer connection.Close()
		_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
		decoder := json.NewDecoder(connection)
		var request queueRequest
		if err := decoder.Decode(&request); err != nil {
			serverError = err
			return
		}
		close(received)
		var next queueRequest
		serverError = decoder.Decode(&next)
	}()
	t.Cleanup(func() {
		cancel()
		_ = listener.Close()
		select {
		case <-serverDone:
		case <-time.After(6 * time.Second):
			t.Error("private RPC fixture did not stop")
		}
	})
	done := make(chan error, 1)
	go func() { _, err := g.QueueControl("snapshot", nil); done <- err }()
	select {
	case <-received:
	case err := <-done:
		t.Fatalf("private RPC ended before it reached the stalled response: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("private RPC did not reach its controlled stalled response")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled RPC returned success")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled private RPC waited for its normal deadline")
	}
	select {
	case <-serverDone:
		if !errors.Is(serverError, io.EOF) {
			t.Fatal("cancellation did not close its owned socket", serverError)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled RPC retained its private connection")
	}
	if _, err := g.QueueControl("snapshot", nil); !errors.Is(err, context.Canceled) {
		t.Fatal("already cancelled control reached I/O", err)
	}
}
