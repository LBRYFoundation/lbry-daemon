package reflector

import "lbry/daemon/blob"

type ReflectorClient struct {
	blobManager blob.BlobManager
}

func NewReflectorClient(blobManager blob.BlobManager) *ReflectorClient {
	return &ReflectorClient{
		blobManager: blobManager,
	}
}

func (reflectorClient *ReflectorClient) Reflect(blobHashes []string) []string {
	// TODO: Implement reflecting
	return []string{}
}
