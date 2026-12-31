package stream

import (
	"fmt"
	"lbry/daemon/blob"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

type StreamServer struct {
	// fetch returns a blob of the blob manager, and whether it has it.
	fetch      func(blobHash string) ([]byte, bool)
	httpServer http.Server
}

func NewContentServer(blobManager blob.BlobManager) *StreamServer {
	return newServer(func(blobHash string) ([]byte, bool) {
		if !blobManager.Has(blobHash) {
			return nil, false
		}
		blobData := blobManager.Get(blobHash)
		return blobData, blobData != nil
	})
}

// NewContentServerFetching serves streams whose blobs fetch gives: it returns a blob and whether it could be
// had. It is how the server gets the blobs that are not in the blob manager from peers.
func NewContentServerFetching(fetch func(blobHash string) ([]byte, bool)) *StreamServer {
	return newServer(fetch)
}

func newServer(fetch func(blobHash string) ([]byte, bool)) *StreamServer {
	contentServeMux := http.NewServeMux()

	server := &StreamServer{
		fetch:      fetch,
		httpServer: http.Server{Handler: contentServeMux},
	}

	contentServeMux.HandleFunc("/stream/{sd_hash}", server.handleStream)

	return server
}

func (contentServer *StreamServer) Start(listener net.Listener) {
	err := contentServer.httpServer.Serve(listener)
	if err != nil && err != http.ErrServerClosed {
		fmt.Println("Error when starting Stream server.")
	}
}

func (contentServer *StreamServer) handleStream(w http.ResponseWriter, req *http.Request) {
	info, _ := debug.ReadBuildInfo()

	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Access-Control-Allow-Headers", "Range")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Expose-Headers", "Accept-Ranges, Content-Length, Content-Range")
	w.Header().Set("Server", "LBRYd/"+info.Main.Version)

	if strings.EqualFold(req.Method, "OPTIONS") {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if strings.EqualFold(req.Method, "GET") || strings.EqualFold(req.Method, "HEAD") {
		sdHash := req.PathValue("sd_hash")

		contentServer.handleSDHash(w, req, sdHash)
		return
	}

	http.Error(w, "HTTP method not allowed.", http.StatusMethodNotAllowed)
}

func (contentServer *StreamServer) handleSDHash(w http.ResponseWriter, req *http.Request, sdHash string) {
	blobData, ok := contentServer.fetch(sdHash)
	if !ok {
		http.Error(w, "Blob not found.", http.StatusNotFound)
		return
	}

	descriptor, err := blob.ParseDescriptor(blobData)
	if err != nil {
		http.Error(w, "Malformed stream descriptor.", http.StatusInternalServerError)
		return
	}

	reader, err := newBlobReader(req.Context(), descriptor, contentServer.fetch)
	if err != nil {
		http.Error(w, "Cannot retrieve the stream: "+err.Error(), http.StatusBadGateway)
		return
	}

	// ServeContent answers Range, If-Range and HEAD, so a player can start at once and seek.
	w.Header().Set("Content-Type", guessMIME(descriptor.SuggestedFileName, descriptor.StreamName))
	http.ServeContent(w, req, "", time.Time{}, reader)
}
