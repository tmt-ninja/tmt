package objectchannel

import (
	"context"
	"net"
	"sync"
	"time"

	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
)

// Owner is the extension socket's generation slot. Serve handles the
// accepted connection on the invoking socket worker until it ends.
type Owner struct {
	accept     sync.Mutex
	mu         sync.Mutex
	stopped    bool
	current    *Client
	joined     chan struct{}
	generation uint64
}

func (o *Owner) Current() (*Client, uint64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stopped || o.current == nil || !o.current.active() {
		return nil, o.generation
	}
	return o.current, o.generation
}

// Serve obtains Host and mount from fresh trusted discovery. An invalid
// candidate never displaces the existing generation.
func (o *Owner) Serve(conn net.Conn, head, rest []byte, until time.Time, discover func() (carrier.Expect, error)) error {
	defer conn.Close()
	expected, err := discover()
	if err != nil {
		return err
	}
	o.accept.Lock()
	o.mu.Lock()
	stopped := o.stopped
	o.mu.Unlock()
	if stopped || !time.Now().Before(until) {
		o.accept.Unlock()
		return ErrUnavailable
	}
	link, err := carrier.AcceptHead(conn, head, rest, expected, carrier.ContractBudgets(), until)
	if err != nil {
		o.accept.Unlock()
		return err
	}
	client, err := New(link)
	if err != nil {
		o.accept.Unlock()
		return err
	}
	o.mu.Lock()
	previous, done := o.current, o.joined
	o.mu.Unlock()
	if previous != nil {
		previous.Close()
		<-done
	}
	o.mu.Lock()
	if o.stopped {
		o.mu.Unlock()
		o.accept.Unlock()
		client.Close()
		return ErrUnavailable
	}
	joined := make(chan struct{})
	o.current, o.joined = client, joined
	o.generation++
	o.mu.Unlock()
	o.accept.Unlock()
	defer close(joined)
	return client.Run()
}

func (o *Owner) Close() {
	o.mu.Lock()
	o.stopped = true
	current, done := o.current, o.joined
	o.mu.Unlock()
	if current != nil {
		current.Close()
		<-done
	}
	o.accept.Lock()
	o.accept.Unlock()
}

type permit struct {
	proof   wire.Uuid4
	origin  wire.Origin
	expires time.Time
	check   Check
}

// Mint retains only the already admitted reference check. A confirmation
// never asks Remote to mint another token or to read the payload.
func (c *Client) Mint(ctx context.Context, b Binding, d model.AttachmentDescriptor, epoch string, selector model.AttachmentSelector, current Check) (wire.MintedRead, error) {
	if !b.origin().Mounted || !c.bus.Supports(wire.MethodMintRead) {
		return wire.MintedRead{}, ErrDenied
	}
	obj, err := readObject(d, epoch, selector)
	if err != nil {
		return wire.MintedRead{}, err
	}
	call := wire.MintReadInput{Object: obj}
	answer, err := c.do(ctx, request{binding: b, call: call, input: call, check: current})
	if err != nil {
		return wire.MintedRead{}, err
	}
	mint, ok := answer.(wire.MintedRead)
	if !ok {
		return wire.MintedRead{}, ErrInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for id, p := range c.permits {
		if !now.Before(p.expires) || !c.origins[p.origin.ID] {
			delete(c.permits, id)
		}
	}
	if _, exists := c.permits[mint.ID]; exists || len(c.permits) >= 512 || !c.active() || !c.origins[b.Context.OriginID] {
		return wire.MintedRead{}, ErrUnavailable
	}
	c.permits[mint.ID] = permit{mint.Proof, b.origin(), now.Add(30 * time.Second), current}
	return mint, nil
}

// Confirm repeats the check a grant was issued under. Nil lets the read go on;
// ErrUnavailable means the check could not finish; anything else is ErrDenied.
func (c *Client) Confirm(ctx context.Context, id, proof string) error {
	token, err := wire.ParseUuid4(id)
	if err != nil {
		return ErrDenied
	}
	c.mu.Lock()
	p, ok := c.permits[token]
	c.mu.Unlock()
	if !ok || proof != p.proof.String() || !time.Now().Before(p.expires) || !c.standing(p.origin) {
		return ErrDenied
	}
	bounded, cancel := context.WithDeadline(ctx, p.expires)
	defer cancel()
	err = p.check(bounded)
	switch {
	case err != nil && refused(err), !c.standing(p.origin):
		return ErrDenied
	case err != nil, bounded.Err() != nil:
		return ErrUnavailable
	}
	return nil
}
