package peer

import "time"

// A request is a few hundred bytes. Anything near this size is a mistake or an attack.
const maxRequestBytes = 64 * 1024

// lbrynet asks about a handful of blobs at a time.
const maxRequestedBlobs = 1000

// A connection that keeps asking for ever is not a peer, it is a hold on the server.
const maxRequestsPerConnection = 100000

const maxConnections = 64

// How long a peer has to send each request, and to take each answer.
const requestTimeout = 30 * time.Second

const (
	MaxBlobSize     = 2 * 1024 * 1024 // 2 MiB
	BlobHashLength  = 96              // SHA-384 hex = 96 chars
	DownloadTimeout = 30 * time.Second
	ConnectTimeout  = 10 * time.Second
)
