package api

import "net/http"

// getCertificate serves the self-signed certificate for download, so a client
// can verify the server without a domain. Any other mode, or a file that
// cannot be read, answers 404.
func (s *server) getCertificate(w http.ResponseWriter, r *http.Request) {
	if s.d.CertMode != "selfsigned" || s.d.CertPEM == nil {
		writeError(w, http.StatusNotFound, codeNotFound, "No self-signed certificate on this server.")
		return
	}
	data := s.d.CertPEM(r.Context())
	if len(data) == 0 {
		writeError(w, http.StatusNotFound, codeNotFound, "No self-signed certificate on this server.")
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="basalith-server.pem"`)
	_, _ = w.Write(data)
}
