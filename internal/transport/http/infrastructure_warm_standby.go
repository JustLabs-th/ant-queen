package httptransport

import "net/http"

func infrastructureWarmStandby(w http.ResponseWriter, r *http.Request) {
	infrastructureControlProxy(w, r, "/warm-standby")
}
