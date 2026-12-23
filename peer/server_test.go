package peer

import (
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"io"
	"lbry/daemon/blob"
	"net"
	"strings"
	"testing"
	"time"
)

func hashOf(data []byte) string {
	sum := sha512.Sum384(data)
	return hex.EncodeToString(sum[:])
}

type fixture struct {
	server  *PeerServer
	address string
	blob    []byte
	hash    string
}

// startServer runs the peer server on a local port with one blob in it. The settings are applied before it starts:
// the server is used by value, so changing it afterwards would not reach the copy that is running.
func startServer(t *testing.T, settings ...func(*PeerServer)) *fixture {
	t.Helper()

	data := bytes.Repeat([]byte("blob data "), 5000)
	hash := hashOf(data)
	blobManager := &blob.DefaultBlobManager{
		Blobs: map[string][]byte{hash: data},
	}
	server := NewPeerServer(blobManager)
	for _, apply := range settings {
		apply(server)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		server.Start(listener)
		close(done)
	}()
	t.Cleanup(func() {
		listener.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("Start did not return after its listener was closed")
		}
	})

	return &fixture{server: server, address: listener.Addr().String(), blob: data, hash: hash}
}

func (f *fixture) connect(t *testing.T) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", f.address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// readObject reads one JSON object, and returns it with whatever was read after it.
func readObject(t *testing.T, conn net.Conn) (map[string]any, []byte) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var buffer []byte
	chunk := make([]byte, 4096)
	for {
		n, err := conn.Read(chunk)
		buffer = append(buffer, chunk[:n]...)
		depth := 0
		for i, b := range buffer {
			if b == '{' {
				depth++
			} else if b == '}' {
				depth--
				if depth == 0 {
					var object map[string]any
					err := json.Unmarshal(buffer[:i+1], &object)
					if err != nil {
						t.Fatalf("reply is not JSON: %q", buffer[:i+1])
					}
					return object, buffer[i+1:]
				}
			}
		}
		if err != nil {
			t.Fatalf("no complete reply: %v (%q)", err, buffer)
		}
	}
}

// expectClosed checks that the server ends the connection, quickly.
func expectClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, err := conn.Read(make([]byte, 16))
	if err == nil {
		t.Fatal("the server answered instead of closing the connection")
	}
	if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
		t.Fatal("the server kept the connection open")
	}
}

func TestRequestedBlobsDoesNotStopTheDaemon(t *testing.T) {
	// Before, requested_blobs was asserted as []string when it is []any, and the panic ended the whole process.
	f := startServer(t)
	conn := f.connect(t)
	conn.Write([]byte(`{"requested_blobs":["` + f.hash + `"]}`))
	reply, _ := readObject(t, conn)
	available, _ := reply["available_blobs"].([]any)
	if len(available) != 1 || available[0] != f.hash {
		t.Fatalf("%v", reply)
	}
}

func TestNothingRequestedIsAnEmptyListAndNotNull(t *testing.T) {
	f := startServer(t)
	conn := f.connect(t)
	conn.Write([]byte(`{"requested_blobs":[]}`))
	reply, _ := readObject(t, conn)
	available, ok := reply["available_blobs"].([]any)
	if !ok || len(available) != 0 {
		t.Fatalf("%v", reply)
	}
}

func TestThePaymentRateIsAnswered(t *testing.T) {
	f := startServer(t)
	conn := f.connect(t)
	conn.Write([]byte(`{"blob_data_payment_rate":0.0}`))
	reply, _ := readObject(t, conn)
	if reply["blob_data_payment_rate"] != "RATE_UNSET" {
		t.Fatalf("%v", reply)
	}
}

func TestADownloadIsTheJSONThenTheRawBytesWithNothingBetween(t *testing.T) {
	f := startServer(t)
	conn := f.connect(t)
	conn.Write([]byte(`{"requested_blob":"` + f.hash + `"}`))

	reply, rest := readObject(t, conn)
	incoming, _ := reply["incoming_blob"].(map[string]any)
	if incoming["blob_hash"] != f.hash || int(incoming["length"].(float64)) != len(f.blob) {
		t.Fatalf("%v", reply)
	}

	// Everything after the closing brace is the blob: a newline there would be taken for its first byte.
	data := append([]byte(nil), rest...)
	if len(data) < len(f.blob) {
		more := make([]byte, len(f.blob)-len(data))
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err := io.ReadFull(conn, more)
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, more...)
	}
	if hashOf(data) != f.hash {
		t.Fatal("the bytes after the JSON are not the blob")
	}
}

func TestTwoRequestsInOneWriteAreBothAnswered(t *testing.T) {
	f := startServer(t)
	conn := f.connect(t)
	conn.Write([]byte(`{"requested_blobs":[]}{"blob_data_payment_rate":0.0}`))
	first, rest := readObject(t, conn)
	if _, ok := first["available_blobs"]; !ok {
		t.Fatalf("%v", first)
	}
	// The second answer may have arrived with the first.
	pending := &prefixConn{Conn: conn, prefix: rest}
	second, _ := readObject(t, pending)
	if second["blob_data_payment_rate"] != "RATE_UNSET" {
		t.Fatalf("%v", second)
	}
}

// prefixConn reads what was already received before reading the connection.
type prefixConn struct {
	net.Conn
	prefix []byte
}

func (c *prefixConn) Read(p []byte) (int, error) {
	if len(c.prefix) > 0 {
		n := copy(p, c.prefix)
		c.prefix = c.prefix[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

func TestARequestOfTheWrongTypeEndsTheConnection(t *testing.T) {
	// Each of these panicked the type assertions before, or was decoded and then ignored.
	for _, body := range []string{
		`{"requested_blob":5}`,
		`{"requested_blobs":"nope"}`,
		`{"requested_blobs":[1,2]}`,
		`{"blob_data_payment_rate":"free"}`,
		`[1,2,3]`,
		// A bare value is complete only when the byte after it arrives, which a client that sends nothing more never does:
		// that one is dropped at the request timeout, tested below.
		"\"text\"\n",
	} {
		f := startServer(t)
		conn := f.connect(t)
		conn.Write([]byte(body))
		expectClosed(t, conn)
	}
}

func TestAMalformedRequestEndsTheConnectionInsteadOfSpinning(t *testing.T) {
	f := startServer(t)
	conn := f.connect(t)
	conn.Write([]byte(`{"requested_blob": nonsense}`))
	expectClosed(t, conn)
}

func TestMoreHashesThanTheLimitEndsTheConnection(t *testing.T) {
	f := startServer(t)
	conn := f.connect(t)
	hashes := make([]string, maxRequestedBlobs+1)
	for i := range hashes {
		hashes[i] = strings.Repeat("a", 96)
	}
	request, _ := json.Marshal(map[string]any{"requested_blobs": hashes})
	conn.Write(request)
	expectClosed(t, conn)
}

func TestARequestBiggerThanTheLimitEndsTheConnection(t *testing.T) {
	f := startServer(t)
	conn := f.connect(t)
	go func() {
		conn.Write([]byte(`{"requested_blob":"`))
		junk := bytes.Repeat([]byte("a"), 4096)
		for i := 0; i < 64; i++ {
			if _, err := conn.Write(junk); err != nil {
				return
			}
		}
	}()
	expectClosed(t, conn)
}

func TestAPeerThatSendsNothingIsDroppedAtTheTimeout(t *testing.T) {
	f := startServer(t, func(server *PeerServer) { server.requestTimeout = 200 * time.Millisecond })
	conn := f.connect(t)
	start := time.Now()
	expectClosed(t, conn)
	if time.Since(start) > 2*time.Second {
		t.Fatalf("dropped after %v", time.Since(start))
	}
}

func TestOnlyTheLimitOfPeersAreServedAtOnce(t *testing.T) {
	f := startServer(t, func(server *PeerServer) { server.slots = make(chan struct{}, 2) })
	first, second := f.connect(t), f.connect(t)

	// Both slots are taken, so a third peer is turned away.
	time.Sleep(100 * time.Millisecond)
	third := f.connect(t)
	expectClosed(t, third)

	// The first two are still served.
	first.Write([]byte(`{"requested_blobs":[]}`))
	readObject(t, first)

	// A slot is free again once a peer leaves, and the server goes on.
	second.Close()
	time.Sleep(200 * time.Millisecond)
	fourth := f.connect(t)
	fourth.Write([]byte(`{"requested_blobs":[]}`))
	readObject(t, fourth)
}

func TestOneBadPeerDoesNotAffectAnother(t *testing.T) {
	f := startServer(t)
	bad := f.connect(t)
	good := f.connect(t)
	bad.Write([]byte(`{"requested_blob":5}`))
	expectClosed(t, bad)
	good.Write([]byte(`{"requested_blobs":["` + f.hash + `"]}`))
	reply, _ := readObject(t, good)
	if available, _ := reply["available_blobs"].([]any); len(available) != 1 {
		t.Fatalf("%v", reply)
	}
}
