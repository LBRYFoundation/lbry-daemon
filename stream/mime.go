package stream

import (
	"encoding/hex"
	"strings"
)

// mimeTypes are the content types of the file extensions a player is most likely to ask for.
var mimeTypes = map[string]string{
	".mp4":  "video/mp4",
	".webm": "video/webm",
	".mkv":  "video/x-matroska",
	".mp3":  "audio/mpeg",
	".flac": "audio/flac",
	".ogg":  "audio/ogg",
	".m4a":  "audio/mp4",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".pdf":  "application/pdf",
}

// guessMIME guesses the content type from the stream's file name: the suggested one, or else the stream's. A
// descriptor holds the names in hexadecimal.
func guessMIME(suggestedName string, streamName string) string {
	name := suggestedName
	if name == "" {
		name = streamName
	}
	if decoded, err := hex.DecodeString(name); err == nil {
		name = string(decoded)
	}
	if dot := strings.LastIndex(name, "."); dot >= 0 {
		if mimeType, known := mimeTypes[strings.ToLower(name[dot:])]; known {
			return mimeType
		}
	}
	return "application/octet-stream"
}
