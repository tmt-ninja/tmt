package ops

import "io"

// Both hook operations accept a single versioned document of at most 64 KiB.
func readHookInput(in io.Reader) *Object {
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(data) > limit {
		return nil
	}
	value, err := Decode(data)
	input, _ := value.(*Object)
	if err != nil || input.Get("version") != Num(1) {
		return nil
	}
	return input
}

// ObserveLifecycle follows valid identity renames in delivery order. Other
// events need no Core discovery. Observations never produce output.
func ObserveLifecycle(in io.Reader) int {
	events, ok := Arr(readHookInput(in).Get("events"))
	if !ok {
		return 2
	}
	var core *Core
	for _, event := range events {
		id, _ := Str(Path(event, "identityId"))
		if Path(event, "kind") != "identity.renamed" || !uuidLike(id) {
			continue
		}
		if core == nil {
			var err *SquadError
			core, err = discoverCore()
			if err != nil {
				return 1
			}
		}
		if err := followUserRename(core, id); err != nil {
			return 1
		}
	}
	return 0
}
