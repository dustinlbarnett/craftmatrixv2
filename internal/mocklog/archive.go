package mocklog

import (
	"archive/tar"
	"compress/gzip"
	"net/http"
)

// Archive answers with a backup that has one small file in it.
func Archive(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/gzip")
	z := gzip.NewWriter(w)
	defer z.Close()
	t := tar.NewWriter(z)
	defer t.Close()
	const text = "motd=A backup\n"
	t.WriteHeader(&tar.Header{Name: "server.properties", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(text))})
	t.Write([]byte(text))
}
