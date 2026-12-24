package reflector

type VersionRequest struct {
	Version *int `json:"version"`
}

type VersionResponse struct {
	Version *int `json:"version"`
}

type BlobHashRequest struct {
	BlobHash *string `json:"blob_hash"`
	BlobSize *uint64 `json:"blob_size"`
}

type BlobHashResponse struct {
	SendBlob *bool `json:"send_blob"`
}

type SDBlobHashRequest struct {
	BlobHash *string `json:"sd_blob_hash"`
	BlobSize *uint64 `json:"sd_blob_size"`
}

type SDBlobHashResponse struct {
	SendSDBlob  *bool     `json:"send_sd_blob"`
	NeededBlobs *[]string `json:"needed_blobs,omitempty"`
}

type ReceivedBlobResponse struct {
	ReceivedBlob bool `json:"received_blob"`
}

type ReceivedSDBlobResponse struct {
	ReceivedSDBlob bool `json:"received_sd_blob"`
}
