package blob

type BlobManager interface {
	Delete(string) error
	Get(string) []byte
	Has(string) bool
	List() []string
	Set(string, []byte) error
}

type StreamDescriptor struct {
	StreamName        string      `json:"stream_name"`
	Key               string      `json:"key"` // hex-encoded AES-128 key
	SuggestedFileName string      `json:"suggested_file_name"`
	StreamHash        string      `json:"stream_hash"`
	StreamType        string      `json:"stream_type"`
	Blobs             []*BlobInfo `json:"blobs"`
}

type BlobInfo struct {
	BlobHash string `json:"blob_hash,omitempty"`
	BlobNum  int    `json:"blob_num"`
	IV       string `json:"iv"` // hex-encoded 16-byte IV
	Length   int    `json:"length"`
}
