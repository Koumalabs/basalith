package api

import "net/http"

type serverBody struct {
	PublicHost      string   `json:"publicHost"`
	PoolerPort      int      `json:"poolerPort"`
	PoolerTLS       bool     `json:"poolerTLS"` // false only if SSLMODE is disable
	PostgresVersion string   `json:"postgresVersion"`
	Connections     int      `json:"connections"`
	MaxConnections  int      `json:"maxConnections"`
	CPUPercent      *float64 `json:"cpuPercent"`
	MemPercent      *float64 `json:"memPercent"`
	DiskPercent     *float64 `json:"diskPercent"`
	VercelRegion    string   `json:"vercelRegion"`
	BackupDir       string   `json:"backupDir"`
	BackupDays      int      `json:"backupRetentionDays"`
	BackupsEnabled  bool     `json:"backupsEnabled"`
	BackupTime      string   `json:"backupTime"`
	Certificate     CertInfo `json:"certificate"`
}

func (s *server) getServer(w http.ResponseWriter, r *http.Request) {
	info, err := s.d.Server.Server(r.Context())
	if err != nil {
		writeInternal(w, r, s.log, "server_info", err)
		return
	}
	set := s.d.Server.Settings()
	b := serverBody{
		PublicHost: set.PublicHost, PoolerPort: set.PoolerPort, PoolerTLS: set.SSLMode != "disable",
		PostgresVersion: info.PostgresVersion, Connections: info.Connections,
		MaxConnections: info.MaxConnections, VercelRegion: s.d.VercelRegion,
		BackupDir: s.d.BackupDir, BackupDays: s.d.BackupRetentionDays,
		BackupsEnabled: s.d.BackupsEnabled, BackupTime: s.d.BackupTime,
	}
	if s.d.CertStatus != nil {
		b.Certificate = s.d.CertStatus(r.Context())
	}
	// If the sampler fails, the percentages stay null.
	if snap, err := s.d.Server.Host(r.Context()); err == nil {
		b.CPUPercent, b.MemPercent, b.DiskPercent = snap.CPUPercent, &snap.MemPercent, &snap.DiskPercent
	} else {
		s.log.Warn("machine sample unavailable", "err", redact(err.Error()))
	}
	writeJSON(w, http.StatusOK, b)
}
