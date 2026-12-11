package core

// LifecycleObservation is committed identity or room evidence for an extension hook.
type LifecycleObservation struct {
	Kind       string
	IdentityID *IdentityID
	Lifetime   *Lifetime
	RoomID     *RoomID
	Revision   *uint64
	Retired    bool
}
