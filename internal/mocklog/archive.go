package mocklog

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
)

// Archive answers with a backup that has one small file in it.
func Archive(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/gzip")
	w.Write(ArchiveFile())
}

// ArchiveFile is that backup. It is always the same.
func ArchiveFile() []byte {
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	t := tar.NewWriter(z)
	const text = "motd=A backup\n"
	t.WriteHeader(&tar.Header{Name: "server.properties", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(text))})
	t.Write([]byte(text))
	t.Close()
	z.Close()
	return out.Bytes()
}
