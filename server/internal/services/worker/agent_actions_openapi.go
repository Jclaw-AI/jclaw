package worker

import (
	"net/http"
)

func (s *Service) handleAgentActionsOpenAPI(w http.ResponseWriter, r *http.Request) {
	workerAgentCatalog.ServeOpenAPI(w, r)
}
