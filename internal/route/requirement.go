package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

func registerRequirementRoutes(mux *http.ServeMux, workflow *controller.Workflow) {
	mux.HandleFunc("GET /api/iterations", workflow.ListIterations)
	mux.HandleFunc("POST /api/iterations", workflow.CreateIteration)
	mux.HandleFunc("DELETE /api/iterations", workflow.DeleteIteration)
	mux.HandleFunc("GET /api/requirements", workflow.ListRequirements)
	mux.HandleFunc("POST /api/requirements", workflow.CreateRequirement)
	mux.HandleFunc("GET /api/requirements/detail", workflow.GetRequirement)
	mux.HandleFunc("PATCH /api/requirements/detail", workflow.UpdateRequirement)
	mux.HandleFunc("DELETE /api/requirements/detail", workflow.DeleteRequirement)
}
