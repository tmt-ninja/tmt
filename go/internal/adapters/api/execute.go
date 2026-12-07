package api

import (
	"context"
	json "encoding/json/v2"
)

// Execute is native api::execute for an in-process command: one v1
// request without attribution, answered with the operation's resource bytes
// or its fault, as `tmt api` would answer the same envelope.
func (s Server) Execute(ctx context.Context, operation string, input any) ([]byte, *Fault) {
	body, err := json.Marshal(map[string]any{"version": ProtocolVersion, "operation": operation, "input": input})
	if err != nil {
		return nil, unavailable()
	}
	session := s.newRequestSession()
	result, err := session.respond(body)
	closeErr := session.close()
	if err != nil {
		return nil, unavailable()
	}
	if result.Status != 0 {
		var answer struct {
			Error *Fault `json:"error"`
		}
		if json.Unmarshal(result.Body, &answer) != nil || answer.Error == nil {
			return nil, unavailable()
		}
		return nil, answer.Error
	}
	if closeErr != nil {
		return nil, unavailable()
	}
	if session.lifecycle != nil {
		session.lifecycle.Flush(ctx)
	}
	return result.Body, nil
}
