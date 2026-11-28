package domain

// SystemStatus groups the current availability of local workflow dependencies.
type SystemStatus struct {
	Connections ConnectionStatus `json:"connections"`
}

// ConnectionStatus contains one availability state for each connected service.
type ConnectionStatus struct {
	Apifox string `json:"apifox"`
	Codex  string `json:"codex"`
	MySQL  string `json:"mysql"`
}
