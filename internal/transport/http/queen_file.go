package httptransport

import (
	"net/http"
	"strings"
)

// QueenFile exports the queen.toml IT deploys so ant-drones and ant-worker on a machine find this queen
// (docs/codex-deployment.md): a new domain, or another company's queen, needs no new build and no new enrollment.
func (a *Admin) QueenFile(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(a.Config.PublicURL) == "" {
		http.Error(w, "Set public_url to the address people reach Ant Queen at, then export queen.toml.", http.StatusConflict)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, struct {
		TOML string `json:"toml"`
	}{queenFileTOML(a.Config.PublicURL)})
}

// queenFileTOML writes the file ant-link's queen_file reads: one url, queen's public address.
func queenFileTOML(publicURL string) string {
	var b strings.Builder
	b.WriteString("# Where Ant Queen is, for ant-drones and ant-worker on this machine. Exported by Ant Queen.\n")
	b.WriteString("# Deploy as %ProgramData%\\Ant\\queen.toml on Windows, /Library/Application Support/Ant/queen.toml on\n")
	b.WriteString("# macOS, /etc/ant/queen.toml on Linux. When Ant Queen moves, deploy the new file: nothing is rebuilt.\n")
	b.WriteString("url = " + tomlString(strings.TrimRight(strings.TrimSpace(publicURL), "/")) + "\n")
	return b.String()
}
