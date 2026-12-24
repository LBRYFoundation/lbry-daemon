package peer

// BlobRequest is the JSON request sent to a blob exchange peer.
type BlobRequest struct {
	BlobDataPaymentRate *float64  `json:"blob_data_payment_rate"`
	RequestedBlob       *string   `json:"requested_blob"`
	RequestedBlobs      *[]string `json:"requested_blobs"`
}

// BlobResponse is the JSON response from a blob exchange peer.
type BlobResponse struct {
	AvailableBlobs []string      `json:"available_blobs,omitempty"`
	PaymentRate    string        `json:"blob_data_payment_rate,omitempty"`
	IncomingBlob   *IncomingBlob `json:"incoming_blob,omitempty"`
	Error          string        `json:"error,omitempty"`
}

type IncomingBlob struct {
	BlobHash string `json:"blob_hash"`
	Length   int    `json:"length"`
}
