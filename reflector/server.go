package reflector

import (
	"encoding/json"
	"fmt"
	"io"
	"lbry/daemon/blob"
	"net"
	"time"
)

type ReflectorServer struct {
	blobManager blob.BlobManager
}

func NewReflectorServer(blobManager blob.BlobManager) *ReflectorServer {
	return &ReflectorServer{
		blobManager: blobManager,
	}
}

func (reflectorServer ReflectorServer) Start(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			fmt.Println("Error accepting:", err)
			continue
		}
		go reflectorServer.handleConnection(conn)
	}
}

func (reflectorServer ReflectorServer) handleConnection(conn net.Conn) {
	defer func(conn net.Conn) {
		_ = conn.Close()
	}(conn)

	conn.SetReadDeadline(time.Now().Add(10 * time.Second)) // Prevent hanging

	jsonDecoder := json.NewDecoder(conn)
	jsonEncoder := json.NewEncoder(conn)

	clientVersion := -1

	var descriptor *blob.StreamDescriptor

	for {
		var rawData json.RawMessage

		err := jsonDecoder.Decode(&rawData)
		if err != nil {
			if err == io.EOF {
				fmt.Println("Client disconnected")
				return
			}
			return
		}

		var versionRequest VersionRequest
		err = json.Unmarshal(rawData, &versionRequest)
		if err != nil {
			fmt.Println(err)
		}
		if clientVersion == -1 {
			if versionRequest.Version != nil {
				clientVersion = *versionRequest.Version
				serverVersion := versionServer

				err = jsonEncoder.Encode(VersionResponse{
					Version: &serverVersion,
				})
				if err != nil {
					fmt.Println(err)
				}
				continue
			}
			fmt.Println("First message should be the client version.")
			return
		}

		var blobHashRequest BlobHashRequest
		err = json.Unmarshal(rawData, &blobHashRequest)
		if err != nil {
			fmt.Println(err)
		}
		if clientVersion >= versionClientLegacy && blobHashRequest.BlobHash != nil && blobHashRequest.BlobSize != nil {
			_, err := blob.DecodeBlobHash(*blobHashRequest.BlobHash)
			if err != nil || *blobHashRequest.BlobSize <= 0 || *blobHashRequest.BlobSize > 2097152 {
				return
			}

			if clientVersion >= versionClient && descriptor == nil {
				return
			}

			hasBlob := reflectorServer.blobManager.Has(*blobHashRequest.BlobHash)
			sendBlob := !hasBlob
			if clientVersion >= versionClient {
				listed := false
				for _, info := range descriptor.ContentBlobs() {
					if info.BlobHash == *blobHashRequest.BlobHash {
						listed = true
						break
					}
				}
				if !listed {
					sendBlob = false
				}
			}

			err = jsonEncoder.Encode(BlobHashResponse{
				SendBlob: &sendBlob,
			})
			if err != nil {
				return
			}

			if sendBlob {
				blobData := make([]byte, *blobHashRequest.BlobSize)
				_, err = io.ReadFull(conn, blobData)
				if err != nil {
					return
				}

				if !blob.ValidateBlobHash(blobData, *blobHashRequest.BlobHash) {
					err = jsonEncoder.Encode(ReceivedBlobResponse{
						ReceivedBlob: false,
					})
					if err != nil {
						return
					}
					return
				}

				err = reflectorServer.blobManager.Set(*blobHashRequest.BlobHash, blobData)
				isReceived := err == nil

				err = jsonEncoder.Encode(ReceivedBlobResponse{
					ReceivedBlob: isReceived,
				})
				if err != nil {
					return
				}
			}
			continue
		}

		var sdBlobHashRequest SDBlobHashRequest
		err = json.Unmarshal(rawData, &sdBlobHashRequest)
		if err != nil {
			fmt.Println(err)
		}
		if clientVersion >= versionClient && sdBlobHashRequest.BlobHash != nil && sdBlobHashRequest.BlobSize != nil {
			_, err := blob.DecodeBlobHash(*sdBlobHashRequest.BlobHash)
			if err != nil || *sdBlobHashRequest.BlobSize <= 0 || *sdBlobHashRequest.BlobSize > 2097152 {
				return
			}

			hasSDBlob := reflectorServer.blobManager.Has(*sdBlobHashRequest.BlobHash)
			sendSDBlob := !hasSDBlob

			var neededBlobs *[]string = nil
			if hasSDBlob {
				neededBlobs = &[]string{}

				descriptor, err = blob.ParseDescriptor(reflectorServer.blobManager.Get(*sdBlobHashRequest.BlobHash))
				if err != nil {
					return
				}

				for _, blobInfo := range descriptor.ContentBlobs() {
					if !reflectorServer.blobManager.Has(blobInfo.BlobHash) {
						*neededBlobs = append(*neededBlobs, blobInfo.BlobHash)
					}
				}
			}

			err = jsonEncoder.Encode(SDBlobHashResponse{
				SendSDBlob:  &sendSDBlob,
				NeededBlobs: neededBlobs,
			})
			if err != nil {
				return
			}

			if sendSDBlob {
				sdBlobData := make([]byte, *sdBlobHashRequest.BlobSize)
				_, err = io.ReadFull(conn, sdBlobData)
				if err != nil {
					return
				}

				if !blob.ValidateBlobHash(sdBlobData, *sdBlobHashRequest.BlobHash) {
					err = jsonEncoder.Encode(ReceivedSDBlobResponse{
						ReceivedSDBlob: false,
					})
					if err != nil {
						return
					}
					return
				}

				descriptor, err = blob.ParseDescriptor(sdBlobData)
				if err != nil {
					err = jsonEncoder.Encode(ReceivedSDBlobResponse{
						ReceivedSDBlob: false,
					})
					if err != nil {
						return
					}
					return
				}

				err = reflectorServer.blobManager.Set(*sdBlobHashRequest.BlobHash, sdBlobData)
				isReceived := descriptor != nil && err == nil

				err = jsonEncoder.Encode(ReceivedSDBlobResponse{
					ReceivedSDBlob: isReceived,
				})
				if err != nil {
					return
				}
			}
			continue
		}

		return
	}
}
