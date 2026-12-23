package peer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"lbry/daemon/blob"
	"net"
	"time"
)

// A request is a few hundred bytes. Anything near this size is a mistake or an attack.
const maxRequestBytes = 64 * 1024

// lbrynet asks about a handful of blobs at a time.
const maxRequestedBlobs = 1000

// A connection that keeps asking for ever is not a peer, it is a hold on the server.
const maxRequestsPerConnection = 100000

const maxConnections = 64

// How long a peer has to send each request, and to take each answer.
const requestTimeout = 30 * time.Second

type PeerServer struct {
	blobManager    blob.BlobManager
	slots          chan struct{} // one for each connection allowed at once
	requestTimeout time.Duration
}

func NewPeerServer(blobManager blob.BlobManager) *PeerServer {
	return &PeerServer{
		blobManager:    blobManager,
		slots:          make(chan struct{}, maxConnections),
		requestTimeout: requestTimeout,
	}
}

func (peerServer PeerServer) Start(listener net.Listener) {
	var backoff time.Duration
	for {
		conn, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			fmt.Println("Error accepting:", err)
			// Out of file descriptors and the like: wait, do not spin.
			backoff = min(max(backoff*2, 5*time.Millisecond), time.Second)
			time.Sleep(backoff)
			continue
		}
		backoff = 0

		select {
		case peerServer.slots <- struct{}{}:
			go peerServer.handleConnection(conn)
		default:
			// Too many peers at once.
			conn.Close()
		}
	}
}

// The fields are typed, so a field of the wrong type is a decode error and never a panic. A pointer tells a field
// that is missing from one that is empty.
type request struct {
	RequestedBlobs      *[]string `json:"requested_blobs"`
	RequestedBlob       *string   `json:"requested_blob"`
	BlobDataPaymentRate *float64  `json:"blob_data_payment_rate"`
}

func (peerServer PeerServer) handleConnection(conn net.Conn) {
	defer func() { <-peerServer.slots }()
	defer conn.Close()
	// One peer can send anything, and none of it may stop the daemon.
	defer func() { recover() }()

	// Bounds how much is read for one request. The decoder reads ahead, so the budget starts again after each one.
	limitedReader := &io.LimitedReader{R: conn, N: maxRequestBytes}
	jsonDecoder := json.NewDecoder(limitedReader)

	for i := 0; i < maxRequestsPerConnection; i++ {
		conn.SetReadDeadline(time.Now().Add(peerServer.requestTimeout))

		var data request
		err := jsonDecoder.Decode(&data)
		if err != nil {
			if err == io.EOF {
				fmt.Println("Client disconnected")
			}
			// A decoder that hit a syntax error returns the same error for ever, so any error ends the connection.
			return
		}
		limitedReader.N = maxRequestBytes

		responseData := map[string]any{}

		if data.RequestedBlobs != nil {
			if len(*data.RequestedBlobs) > maxRequestedBlobs {
				return
			}
			responseData["available_blobs"] = peerServer.getAvailableBlobs(*data.RequestedBlobs)
		}

		if data.BlobDataPaymentRate != nil {
			responseData["blob_data_payment_rate"] = getBlobDataPaymentRate(*data.BlobDataPaymentRate)
		}

		var incomingBlob map[string]any
		var blobData []byte

		if data.RequestedBlob != nil {
			incomingBlob, blobData = peerServer.getRequestedBlob(*data.RequestedBlob)
			responseData["incoming_blob"] = incomingBlob
		}

		// Not json.Encoder.Encode: that adds a newline, and the blob follows the JSON directly. A client that counts
		// bytes takes the newline for the first byte of the blob, and the blob fails its hash.
		responseJSON, err := json.Marshal(responseData)
		if err != nil {
			return
		}
		conn.SetWriteDeadline(time.Now().Add(peerServer.requestTimeout))
		_, err = conn.Write(responseJSON)
		if err != nil {
			return
		}
		if blobData != nil {
			_, err = conn.Write(blobData)
			if err != nil {
				return
			}
		}
	}
}

func (peerServer PeerServer) getAvailableBlobs(requestedBlobs []string) []string {
	// Not nil: an empty answer is [] in the JSON, and not null.
	availableBlobs := make([]string, 0)

	for _, requestedBlob := range requestedBlobs {
		if peerServer.blobManager.Has(requestedBlob) {
			availableBlobs = append(availableBlobs, requestedBlob)
		}
	}

	return availableBlobs
}

func getBlobDataPaymentRate(blobDataPaymentRate float64) string {
	// TODO
	return "RATE_UNSET"
}

func (peerServer PeerServer) getRequestedBlob(requestedBlob string) (map[string]any, []byte) {
	if peerServer.blobManager.Has(requestedBlob) {
		blobData := peerServer.blobManager.Get(requestedBlob)
		return map[string]any{
			"blob_hash": requestedBlob,
			"length":    len(blobData),
		}, blobData
	}

	return map[string]any{
		"blob_hash": "",
		"length":    0,
		"error":     "Blob not found.",
	}, nil
}
