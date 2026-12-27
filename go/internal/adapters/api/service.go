package api

import (
	"context"
	json "encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
)

const (
	boardService  = "board.service"
	serviceStart  = "service.start"
	serviceStop   = "service.stop"
	serviceEnsure = "service.ensure"
	serviceDuty   = "service.duty"
)

// ServiceActions binds the CLI's one implementation of the background clock's
// operations. Each returns the state after the action.
type ServiceActions struct {
	Read, Start, Stop, Ensure func(context.Context, *storage.Storage) (tick.ServiceStatus, error)
}

func (s *requestSession) respondService(ctx context.Context, req Request) (any, *Fault) {
	action := map[string]func(context.Context, *storage.Storage) (tick.ServiceStatus, error){
		boardService: s.service.Read, serviceStart: s.service.Start, serviceStop: s.service.Stop,
		serviceEnsure: s.service.Ensure, serviceDuty: s.service.Ensure,
	}[req.Operation]
	var duty struct {
		Name   string `json:"name"`
		Active *bool  `json:"active"`
	}
	if req.Operation == serviceDuty {
		if json.Unmarshal(req.Input, &duty, json.RejectUnknownMembers(true)) != nil || duty.Name != tick.DutyIdleScan || duty.Active == nil {
			return nil, invalid()
		}
	} else if !emptyObject(req.Input) {
		return nil, invalid()
	}
	if action == nil {
		return nil, unavailable()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if req.Operation == serviceDuty {
		if err := tick.SetServiceDuty(s.root, duty.Name, *duty.Active); err != nil {
			return nil, serviceFault(err)
		}
	}
	status, err := action(ctx, s.store)
	if err != nil {
		return nil, serviceFault(err)
	}
	return status, nil
}

func serviceFault(err error) *Fault {
	var hung *tick.HungError
	if errors.As(err, &hung) {
		return &Fault{Code: tick.ServiceClockHung, Message: hung.Error()}
	}
	if errors.Is(err, tick.ErrServiceSandboxed) {
		return &Fault{Code: "SERVICE_SANDBOXED", Message: tick.ErrServiceSandboxed.Error()}
	}
	if errors.Is(err, tick.ErrServiceRecord) {
		return &Fault{Code: "SERVICE_RECORD_DAMAGED", Message: tick.ErrServiceRecord.Error()}
	}
	return &Fault{Code: "SERVICE_UNAVAILABLE", Message: "The background clock's state could not be read or changed."}
}
