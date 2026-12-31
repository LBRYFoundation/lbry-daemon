package reflector

import (
	"encoding/json"
	"errors"
	"io"
	"lbry/daemon/blob"
	"net"
	"reflect"
	"sync"
	"testing"
	"time"
)

var errCovConn = errors.New("cov: connection error")

type covAddr string

func (a covAddr) Network() string { return "tcp" }
func (a covAddr) String() string  { return string(a) }

func covPtr[T any](value T) *T {
	return &value
}

// covConn is a deterministic net.Conn stub. Read returns one queued chunk per
// call (then EOF), and writes can be made to fail or return zero at chosen
// call numbers. Returning one chunk per Read keeps json.Decoder from reading
// ahead into raw binary data queued for later.
type covConn struct {
	mu sync.Mutex

	chunks  [][]byte
	current []byte

	readErr error

	writes       int
	failWriteAt  int
	writeZeroAt  int
	failedWrite  error
	closed       bool
	closeCh      chan struct{}
	closeOnce    sync.Once
	setReadErr   error
	setWriteErr  error
	setDeadlineE error
}

func newCovConn(chunks ...[]byte) *covConn {
	return &covConn{chunks: chunks}
}

func covJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

func (c *covConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.current) == 0 {
		if len(c.chunks) == 0 {
			if c.readErr != nil {
				return 0, c.readErr
			}
			return 0, io.EOF
		}
		c.current = c.chunks[0]
		c.chunks = c.chunks[1:]
	}
	n := copy(p, c.current)
	c.current = c.current[n:]
	return n, nil
}

func (c *covConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes++
	if c.failWriteAt > 0 && c.writes == c.failWriteAt {
		if c.failedWrite != nil {
			return 0, c.failedWrite
		}
		return 0, errCovConn
	}
	if c.writeZeroAt > 0 && c.writes == c.writeZeroAt {
		return 0, nil
	}
	return len(p), nil
}

func (c *covConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	if c.closeCh != nil {
		c.closeOnce.Do(func() { close(c.closeCh) })
	}
	return nil
}

func (c *covConn) LocalAddr() net.Addr  { return covAddr("local") }
func (c *covConn) RemoteAddr() net.Addr { return covAddr("remote") }

func (c *covConn) SetDeadline(time.Time) error {
	if c.setDeadlineE != nil {
		return c.setDeadlineE
	}
	return nil
}

func (c *covConn) SetReadDeadline(time.Time) error {
	if c.setReadErr != nil {
		return c.setReadErr
	}
	return nil
}

func (c *covConn) SetWriteDeadline(time.Time) error {
	if c.setWriteErr != nil {
		return c.setWriteErr
	}
	return nil
}

func (c *covConn) writeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writes
}

func covSession(conn net.Conn) *reflectorSession {
	return &reflectorSession{
		conn:    conn,
		decoder: json.NewDecoder(conn),
		timeout: time.Second,
	}
}

func covClosedLocalAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func TestCovClientDefaults(t *testing.T) {
	client := NewReflectorClient(blob.NewMemoryBlobManager())
	client.Address = ""
	client.Timeout = 0
	if got := client.address(); got != defaultReflectorAddress {
		t.Fatalf("address() = %q, want %q", got, defaultReflectorAddress)
	}
	if got := client.timeout(); got != defaultReflectorTimeout {
		t.Fatalf("timeout() = %v, want %v", got, defaultReflectorTimeout)
	}
}

func TestCovClientSessionErrors(t *testing.T) {
	t.Run("write deadline", func(t *testing.T) {
		conn := &covConn{setWriteErr: errCovConn}
		if err := covSession(conn).write([]byte("data")); err == nil {
			t.Fatal("expected write deadline error")
		}
	})
	t.Run("write error", func(t *testing.T) {
		conn := &covConn{failWriteAt: 1}
		if err := covSession(conn).write([]byte("data")); err == nil {
			t.Fatal("expected write error")
		}
	})
	t.Run("short write", func(t *testing.T) {
		conn := &covConn{writeZeroAt: 1}
		err := covSession(conn).write([]byte("data"))
		if !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("write error = %v, want %v", err, io.ErrShortWrite)
		}
	})
	t.Run("read deadline", func(t *testing.T) {
		conn := &covConn{setReadErr: errCovConn}
		var value any
		if err := covSession(conn).read(&value); err == nil {
			t.Fatal("expected read deadline error")
		}
	})
	t.Run("request marshal error", func(t *testing.T) {
		conn := newCovConn()
		if err := covSession(conn).request(func() {}, &struct{}{}); err == nil {
			t.Fatal("expected marshal error")
		}
		if conn.writeCount() != 0 {
			t.Fatal("request wrote despite marshal error")
		}
	})
	t.Run("request write error", func(t *testing.T) {
		conn := &covConn{setWriteErr: errCovConn}
		if err := covSession(conn).request(map[string]string{"x": "y"}, &struct{}{}); err == nil {
			t.Fatal("expected write error")
		}
	})
}

func TestCovDialErrors(t *testing.T) {
	t.Run("dial failure", func(t *testing.T) {
		client := newClientForAddress(blob.NewMemoryBlobManager(), covClosedLocalAddress(t))
		if _, err := client.dial(versionClient); err == nil {
			t.Fatal("expected dial error")
		}
	})

	t.Run("handshake failure", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()

		done := make(chan struct{})
		go func() {
			defer close(done)
			conn, err := listener.Accept()
			if err == nil {
				conn.Close()
			}
		}()

		client := newClientForAddress(blob.NewMemoryBlobManager(), listener.Addr().String())
		if _, err := client.dial(versionClient); err == nil {
			t.Fatal("expected handshake error")
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("mock reflector did not finish")
		}
	})
}

func TestCovStreamGroupHelpers(t *testing.T) {
	group := &streamGroup{}
	group.addContent("a")
	group.addContent("a")
	if !reflect.DeepEqual(group.contents, []string{"a"}) {
		t.Fatalf("contents = %v, want [a]", group.contents)
	}
	if !group.wants("a") || group.wants("b") {
		t.Fatalf("wants returned unexpected result for %v", group.contentSet)
	}

	descriptor := &blob.StreamDescriptor{
		Blobs: []*blob.BlobInfo{{BlobHash: "a", Length: 1}},
	}
	if !descriptorContains(descriptor, "a") {
		t.Fatal("descriptor should contain a")
	}
	if descriptorContains(descriptor, "b") {
		t.Fatal("descriptor should not contain b")
	}

	got := uniqueBlobHashes([]string{"", "a", "a", "b", ""})
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("uniqueBlobHashes = %v, want [a b]", got)
	}
}

func TestCovBuildGroupsSkips(t *testing.T) {
	manager := blob.NewMemoryBlobManager()
	seedBlob(t, manager, "empty-requested", []byte{})
	seedBlob(t, manager, "invalid-requested", []byte("not a descriptor"))
	seedBlob(t, manager, "empty-candidate", []byte{})
	client := NewReflectorClient(manager)

	groups := client.buildGroups([]string{"missing-requested", "empty-requested", "invalid-requested"})
	if len(groups) != 0 {
		t.Fatalf("groups = %d, want 0", len(groups))
	}
}

func TestCovSendBlobBranches(t *testing.T) {
	data := []byte("cov blob data")
	hash := testHash(data)
	manager := blob.NewMemoryBlobManager()
	seedBlob(t, manager, hash, data)
	client := NewReflectorClient(manager)

	t.Run("missing blob", func(t *testing.T) {
		ok, err := client.sendBlob(covSession(newCovConn()), "missing")
		if ok || err != nil {
			t.Fatalf("sendBlob = (%v, %v), want (false, nil)", ok, err)
		}
	})

	t.Run("empty or invalid blob", func(t *testing.T) {
		badManager := blob.NewMemoryBlobManager()
		seedBlob(t, badManager, "empty", []byte{})
		seedBlob(t, badManager, "bad", []byte("bad data"))
		badClient := NewReflectorClient(badManager)
		for _, item := range []string{"empty", "bad"} {
			ok, err := badClient.sendBlob(covSession(newCovConn()), item)
			if ok || err != nil {
				t.Fatalf("sendBlob(%q) = (%v, %v), want (false, nil)", item, ok, err)
			}
		}
	})

	t.Run("request error", func(t *testing.T) {
		conn := &covConn{setWriteErr: errCovConn}
		if _, err := client.sendBlob(covSession(conn), hash); err == nil {
			t.Fatal("expected request error")
		}
	})

	t.Run("missing send_blob", func(t *testing.T) {
		conn := newCovConn(covJSON(t, map[string]any{}))
		if _, err := client.sendBlob(covSession(conn), hash); err == nil {
			t.Fatal("expected missing send_blob error")
		}
	})

	t.Run("send_blob false", func(t *testing.T) {
		conn := newCovConn(covJSON(t, map[string]any{"send_blob": false}))
		ok, err := client.sendBlob(covSession(conn), hash)
		if ok || err != nil {
			t.Fatalf("sendBlob = (%v, %v), want (false, nil)", ok, err)
		}
	})

	t.Run("blob write error", func(t *testing.T) {
		conn := newCovConn(covJSON(t, map[string]any{"send_blob": true}))
		conn.failWriteAt = 2
		if _, err := client.sendBlob(covSession(conn), hash); err == nil {
			t.Fatal("expected blob write error")
		}
	})

	t.Run("received read error", func(t *testing.T) {
		conn := newCovConn(covJSON(t, map[string]any{"send_blob": true}))
		if _, err := client.sendBlob(covSession(conn), hash); err == nil {
			t.Fatal("expected received read error")
		}
	})
}

func TestCovReflectGroupV1Failures(t *testing.T) {
	newGroup := func() *streamGroup {
		return &streamGroup{
			sdHash:     "sd-hash",
			sdData:     []byte("sd-data"),
			contentSet: map[string]bool{},
		}
	}

	t.Run("request error", func(t *testing.T) {
		conn := &covConn{setWriteErr: errCovConn}
		sent, err := NewReflectorClient(blob.NewMemoryBlobManager()).reflectGroupV1(covSession(conn), newGroup())
		if err == nil || len(sent) != 0 {
			t.Fatalf("reflectGroupV1 = (%v, %v), want empty and error", sent, err)
		}
	})

	t.Run("missing send_sd_blob", func(t *testing.T) {
		conn := newCovConn(covJSON(t, map[string]any{}))
		if _, err := NewReflectorClient(blob.NewMemoryBlobManager()).reflectGroupV1(covSession(conn), newGroup()); err == nil {
			t.Fatal("expected missing send_sd_blob error")
		}
	})

	t.Run("SD write error", func(t *testing.T) {
		conn := newCovConn(covJSON(t, map[string]any{"send_sd_blob": true}))
		conn.failWriteAt = 2
		if _, err := NewReflectorClient(blob.NewMemoryBlobManager()).reflectGroupV1(covSession(conn), newGroup()); err == nil {
			t.Fatal("expected SD write error")
		}
	})

	t.Run("SD received read error", func(t *testing.T) {
		conn := newCovConn(covJSON(t, map[string]any{"send_sd_blob": true}))
		if _, err := NewReflectorClient(blob.NewMemoryBlobManager()).reflectGroupV1(covSession(conn), newGroup()); err == nil {
			t.Fatal("expected SD received read error")
		}
	})

	t.Run("SD not received", func(t *testing.T) {
		conn := newCovConn(
			covJSON(t, map[string]any{"send_sd_blob": true}),
			covJSON(t, map[string]any{"received_sd_blob": false}),
		)
		sent, err := NewReflectorClient(blob.NewMemoryBlobManager()).reflectGroupV1(covSession(conn), newGroup())
		if err != nil || len(sent) != 0 {
			t.Fatalf("reflectGroupV1 = (%v, %v), want empty and nil", sent, err)
		}
	})

	t.Run("skip needed blobs", func(t *testing.T) {
		group := newGroup()
		group.contentSet["wanted"] = true
		conn := newCovConn(covJSON(t, map[string]any{
			"send_sd_blob": false,
			"needed_blobs": []string{"unwanted", "wanted"},
		}))
		sent, err := NewReflectorClient(blob.NewMemoryBlobManager()).reflectGroupV1(covSession(conn), group)
		if err != nil || len(sent) != 0 {
			t.Fatalf("reflectGroupV1 = (%v, %v), want empty and nil", sent, err)
		}
	})

	t.Run("duplicate needed blob", func(t *testing.T) {
		data := []byte("cov duplicate content")
		hash := testHash(data)
		manager := blob.NewMemoryBlobManager()
		seedBlob(t, manager, hash, data)
		group := newGroup()
		group.contentSet[hash] = true
		group.contents = []string{hash}
		conn := newCovConn(
			covJSON(t, map[string]any{
				"send_sd_blob": false,
				"needed_blobs": []string{hash, hash},
			}),
			covJSON(t, map[string]any{"send_blob": false}),
		)
		sent, err := NewReflectorClient(manager).reflectGroupV1(covSession(conn), group)
		if err != nil || len(sent) != 0 {
			t.Fatalf("reflectGroupV1 = (%v, %v), want empty and nil", sent, err)
		}
	})

	t.Run("sendBlob error in needed loop", func(t *testing.T) {
		data := []byte("cov senderror content")
		hash := testHash(data)
		manager := blob.NewMemoryBlobManager()
		seedBlob(t, manager, hash, data)
		group := newGroup()
		group.contentSet[hash] = true
		group.contents = []string{hash}
		conn := newCovConn(covJSON(t, map[string]any{
			"send_sd_blob": false,
			"needed_blobs": []string{hash},
		}))
		sent, err := NewReflectorClient(manager).reflectGroupV1(covSession(conn), group)
		if err == nil || len(sent) != 0 {
			t.Fatalf("reflectGroupV1 = (%v, %v), want empty and error", sent, err)
		}
	})
}

func TestCovReflectVersion1Errors(t *testing.T) {
	t.Run("later dial error", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()

		done := make(chan struct{})
		go func() {
			defer close(done)
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			// Closing the listener after the first connection makes the
			// second group's dial fail deterministically.
			_ = listener.Close()
			defer conn.Close()

			decoder := json.NewDecoder(conn)
			encoder := json.NewEncoder(conn)
			var versionRequest VersionRequest
			if decoder.Decode(&versionRequest) != nil {
				return
			}
			if encoder.Encode(VersionResponse{Version: covPtr(versionServer)}) != nil {
				return
			}
			var sdRequest SDBlobHashRequest
			if decoder.Decode(&sdRequest) != nil {
				return
			}
			_ = encoder.Encode(SDBlobHashResponse{SendSDBlob: covPtr(false)})
		}()

		client := newClientForAddress(blob.NewMemoryBlobManager(), listener.Addr().String())
		groups := []*streamGroup{
			{sdHash: "first", sdData: []byte("sd"), contentSet: map[string]bool{}},
			{sdHash: "second", sdData: []byte("sd"), contentSet: map[string]bool{}},
		}
		sent, handshakeFailed := client.reflectVersion1(groups)
		if handshakeFailed {
			t.Fatal("second group dial failure must not fall back to version 0")
		}
		if len(sent) != 0 {
			t.Fatalf("sent = %v, want empty", sent)
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("mock reflector did not finish")
		}
	})

	t.Run("group error", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()

		done := make(chan struct{})
		go func() {
			defer close(done)
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer conn.Close()

			decoder := json.NewDecoder(conn)
			encoder := json.NewEncoder(conn)
			var versionRequest VersionRequest
			if decoder.Decode(&versionRequest) != nil {
				return
			}
			if encoder.Encode(VersionResponse{Version: covPtr(versionServer)}) != nil {
				return
			}
			var sdRequest SDBlobHashRequest
			if decoder.Decode(&sdRequest) != nil {
				return
			}
			// Missing send_sd_blob makes reflectGroupV1 fail.
			_ = encoder.Encode(map[string]any{})
		}()

		client := newClientForAddress(blob.NewMemoryBlobManager(), listener.Addr().String())
		groups := []*streamGroup{
			{sdHash: "first", sdData: []byte("sd"), contentSet: map[string]bool{}},
		}
		sent, handshakeFailed := client.reflectVersion1(groups)
		if handshakeFailed {
			t.Fatal("group failure must not fall back to version 0")
		}
		if len(sent) != 0 {
			t.Fatalf("sent = %v, want empty", sent)
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("mock reflector did not finish")
		}
	})
}

func TestCovReflectVersion0Errors(t *testing.T) {
	t.Run("no hashes", func(t *testing.T) {
		client := NewReflectorClient(blob.NewMemoryBlobManager())
		if got := client.reflectVersion0(nil); len(got) != 0 {
			t.Fatalf("reflectVersion0 = %v, want empty", got)
		}
	})

	t.Run("dial error", func(t *testing.T) {
		client := newClientForAddress(blob.NewMemoryBlobManager(), covClosedLocalAddress(t))
		if got := client.reflectVersion0([]string{"some-hash"}); len(got) != 0 {
			t.Fatalf("reflectVersion0 = %v, want empty", got)
		}
	})

	t.Run("sendBlob error breaks loop", func(t *testing.T) {
		data := []byte("legacy error blob")
		hash := testHash(data)
		manager := blob.NewMemoryBlobManager()
		seedBlob(t, manager, hash, data)

		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()

		done := make(chan struct{})
		go func() {
			defer close(done)
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer conn.Close()

			decoder := json.NewDecoder(conn)
			encoder := json.NewEncoder(conn)
			var versionRequest VersionRequest
			if decoder.Decode(&versionRequest) != nil {
				return
			}
			legacy := versionClientLegacy
			if encoder.Encode(VersionResponse{Version: &legacy}) != nil {
				return
			}
			var blobRequest BlobHashRequest
			// Decode the blob request, then close without answering so the
			// client's sendBlob fails and reflectVersion0 stops its loop.
			_ = decoder.Decode(&blobRequest)
		}()

		client := newClientForAddress(manager, listener.Addr().String())
		if got := client.reflectVersion0([]string{hash}); len(got) != 0 {
			t.Fatalf("reflectVersion0 = %v, want empty", got)
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("mock reflector did not finish")
		}
	})
}

func TestCovReflectEmpty(t *testing.T) {
	client := NewReflectorClient(blob.NewMemoryBlobManager())
	got := client.Reflect([]string{"", ""})
	if !reflect.DeepEqual(got, []string{}) {
		t.Fatalf("Reflect = %#v, want empty non-nil slice", got)
	}
}

type covListener struct {
	mu      sync.Mutex
	accepts int
	conn    net.Conn
	block   chan struct{}
}

func (l *covListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	index := l.accepts
	l.accepts++
	l.mu.Unlock()
	switch index {
	case 0:
		return nil, errors.New("cov: accept failed")
	case 1:
		return l.conn, nil
	default:
		// Start loops forever after an Accept error, so block instead of
		// spinning once the desired sequence is exhausted.
		<-l.block
		return nil, errors.New("cov: listener closed")
	}
}

func (l *covListener) Close() error   { return nil }
func (l *covListener) Addr() net.Addr { return covAddr("listener") }

func TestCovServerStart(t *testing.T) {
	conn := newCovConn(covJSON(t, map[string]any{"version": 1}))
	conn.closeCh = make(chan struct{})
	listener := &covListener{conn: conn, block: make(chan struct{})}
	server := NewReflectorServer(blob.NewMemoryBlobManager())

	go server.Start(listener)

	select {
	case <-conn.closeCh:
	case <-time.After(time.Second):
		t.Fatal("Start did not accept and handle the connection")
	}
	listener.mu.Lock()
	accepts := listener.accepts
	listener.mu.Unlock()
	if accepts < 2 {
		t.Fatalf("Accept called %d times, want at least 2", accepts)
	}
	if conn.writeCount() == 0 {
		t.Fatal("Start did not let handleConnection reply to the handshake")
	}
}

func TestCovServerHandleConnectionErrors(t *testing.T) {
	t.Run("version request unmarshal error", func(t *testing.T) {
		conn := newCovConn(covJSON(t, map[string]any{"version": "not-an-int"}))
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
	})

	t.Run("blob request unmarshal error", func(t *testing.T) {
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClient}),
			covJSON(t, map[string]any{"blob_hash": 123}),
		)
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
	})

	t.Run("SD request unmarshal error", func(t *testing.T) {
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClient}),
			covJSON(t, map[string]any{"sd_blob_hash": 123}),
		)
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
	})

	t.Run("handshake encode error", func(t *testing.T) {
		conn := newCovConn(covJSON(t, map[string]any{"version": versionClient}))
		conn.failWriteAt = 1
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
		if conn.writeCount() != 1 {
			t.Fatalf("writes = %d, want 1", conn.writeCount())
		}
	})

	t.Run("non-request message after handshake", func(t *testing.T) {
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClient}),
			covJSON(t, map[string]any{"something": "else"}),
		)
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
	})

	t.Run("blob hash response encode error", func(t *testing.T) {
		hash := testHash([]byte("abc"))
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClientLegacy}),
			covJSON(t, map[string]any{"blob_hash": hash, "blob_size": 3}),
		)
		conn.failWriteAt = 2
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
		if conn.writeCount() != 2 {
			t.Fatalf("writes = %d, want 2", conn.writeCount())
		}
	})

	t.Run("blob data read error", func(t *testing.T) {
		hash := testHash([]byte("abc"))
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClientLegacy}),
			covJSON(t, map[string]any{"blob_hash": hash, "blob_size": 3}),
		)
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
	})

	t.Run("invalid blob response encode error", func(t *testing.T) {
		hash := testHash([]byte("abc"))
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClientLegacy}),
			covJSON(t, map[string]any{"blob_hash": hash, "blob_size": 3}),
			[]byte("xyz"),
		)
		conn.failWriteAt = 3
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
		if conn.writeCount() != 3 {
			t.Fatalf("writes = %d, want 3", conn.writeCount())
		}
	})

	t.Run("received blob response encode error", func(t *testing.T) {
		data := []byte("abc")
		hash := testHash(data)
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClientLegacy}),
			covJSON(t, map[string]any{"blob_hash": hash, "blob_size": len(data)}),
			data,
		)
		conn.failWriteAt = 3
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
		if conn.writeCount() != 3 {
			t.Fatalf("writes = %d, want 3", conn.writeCount())
		}
	})

	t.Run("existing SD parse error", func(t *testing.T) {
		data := []byte("not a descriptor")
		hash := testHash(data)
		manager := blob.NewMemoryBlobManager()
		seedBlob(t, manager, hash, data)
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClient}),
			covJSON(t, map[string]any{"sd_blob_hash": hash, "sd_blob_size": len(data)}),
		)
		NewReflectorServer(manager).handleConnection(conn)
	})

	t.Run("SD response encode error", func(t *testing.T) {
		stream := newTestStream(t)
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClient}),
			covJSON(t, map[string]any{"sd_blob_hash": stream.sdHash, "sd_blob_size": len(stream.sdBlob)}),
		)
		conn.failWriteAt = 2
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
		if conn.writeCount() != 2 {
			t.Fatalf("writes = %d, want 2", conn.writeCount())
		}
	})

	t.Run("SD data read error", func(t *testing.T) {
		stream := newTestStream(t)
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClient}),
			covJSON(t, map[string]any{"sd_blob_hash": stream.sdHash, "sd_blob_size": len(stream.sdBlob)}),
		)
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
	})

	t.Run("invalid SD response encode error", func(t *testing.T) {
		expectedHash := testHash([]byte("expected SD data"))
		wrongData := []byte("wrong SD data")
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClient}),
			covJSON(t, map[string]any{"sd_blob_hash": expectedHash, "sd_blob_size": len(wrongData)}),
			wrongData,
		)
		conn.failWriteAt = 3
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
		if conn.writeCount() != 3 {
			t.Fatalf("writes = %d, want 3", conn.writeCount())
		}
	})

	t.Run("invalid descriptor response encode error", func(t *testing.T) {
		invalidData := []byte("{bad descriptor")
		hash := testHash(invalidData)
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClient}),
			covJSON(t, map[string]any{"sd_blob_hash": hash, "sd_blob_size": len(invalidData)}),
			invalidData,
		)
		conn.failWriteAt = 3
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
		if conn.writeCount() != 3 {
			t.Fatalf("writes = %d, want 3", conn.writeCount())
		}
	})

	t.Run("received SD response encode error", func(t *testing.T) {
		stream := newTestStream(t, []byte("content"))
		conn := newCovConn(
			covJSON(t, map[string]any{"version": versionClient}),
			covJSON(t, map[string]any{"sd_blob_hash": stream.sdHash, "sd_blob_size": len(stream.sdBlob)}),
			stream.sdBlob,
		)
		conn.failWriteAt = 3
		NewReflectorServer(blob.NewMemoryBlobManager()).handleConnection(conn)
		if conn.writeCount() != 3 {
			t.Fatalf("writes = %d, want 3", conn.writeCount())
		}
	})
}
