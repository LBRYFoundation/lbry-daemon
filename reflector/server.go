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

	for {
		var rawData json.RawMessage

		err := jsonDecoder.Decode(&rawData)
		if err != nil {
			if err == io.EOF {
				fmt.Println("Client disconnected")
				return
			}
			continue
		}

		var versionRequest VersionRequest
		isVersionRequest := json.Unmarshal(rawData, &versionRequest) != nil
		if clientVersion == -1 {
			if isVersionRequest {
				clientVersion = versionRequest.Version

				_ = jsonEncoder.Encode(VersionResponse{
					Version: versionRequest.Version,
				})
				continue
			}
			fmt.Println("First message should be the client version.")
			return
		}

		var blobHashRequest BlobHashRequest
		isBlobHashRequest := json.Unmarshal(rawData, &versionRequest) != nil
		if clientVersion >= 0 && isBlobHashRequest {
			if len(blobHashRequest.BlobHash) != 96 || blobHashRequest.BlobSize <= 0 || blobHashRequest.BlobSize > 2097152 {
				return
			}

			jsonEncoder.Encode(BlobHashResponse{
				SendBlob: true, // TODO: Improve response
			})

			blobData := make([]byte, blobHashRequest.BlobSize)
			_, err := io.ReadFull(conn, blobData)
			if err != nil {
				return
			}

			err = reflectorServer.blobManager.Set(blobHashRequest.BlobHash, blobData)

			jsonEncoder.Encode(ReceivedBlobResponse{
				ReceivedBlob: err == nil,
			})
			if err != nil {
				return
			}
			continue
		}

		var sdBlobHashRequest SDBlobHashRequest
		isSDBlobHashRequest := json.Unmarshal(rawData, &versionRequest) != nil
		if clientVersion >= 1 && isSDBlobHashRequest {
			if len(sdBlobHashRequest.BlobHash) != 96 || sdBlobHashRequest.BlobSize <= 0 || sdBlobHashRequest.BlobSize > 2097152 {
				return
			}

			jsonEncoder.Encode(SDBlobHashResponse{
				SendSDBlob: true, // TODO: Improve response
			})

			sdBlobData := make([]byte, sdBlobHashRequest.BlobSize)
			_, err := io.ReadFull(conn, sdBlobData)
			if err != nil {
				return
			}

			err = reflectorServer.blobManager.Set(sdBlobHashRequest.BlobHash, sdBlobData)

			jsonEncoder.Encode(ReceivedSDBlobResponse{
				ReceivedSDBlob: err == nil,
			})
			if err != nil {
				return
			}
			continue
		}

		return
	}
}
