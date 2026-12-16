package ops

// Resolve both ends on the invoking server. A member's terminal ID is
// not the pane ID accepted by Herdr's swap command.
func swapHerdr(core *Core, target, direction string) (bool, *SquadError) {
	unavailable := refusedAction("Could not verify the agent and the pane beside this board in Herdr.")
	host := currentBoardHost(core)
	if host == nil || host.herdr == "" {
		return false, unavailable
	}
	invoking, ok := host.invokingPane()
	if !ok || invoking == "" {
		return false, unavailable
	}
	board, _ := Str(Path(herdrPane(invoking), "pane_id"))
	if board == "" {
		return false, unavailable
	}
	neighbor, _ := Str(Path(herdrCommand("pane", "neighbor", "--pane", board, "--direction", direction), "neighbor", "neighbor_pane_id"))
	if neighbor == "" || neighbor == board {
		return false, unavailable
	}
	member, err := core.JSONWithOperands([]string{"ls"}, []string{target})
	if err != nil {
		return false, err
	}
	terminal, _ := Str(Path(member, "pane", "id"))
	if terminal == "" || Path(member, "identity", "id") != target || Path(member, "presence") != "active" || Path(member, "pane", "location", "host") != "herdr" {
		return false, unavailable
	}
	pane := herdrPane(terminal)
	source, _ := Str(Path(pane, "pane_id"))
	if source == "" || source == board || Path(pane, "terminal_id") != terminal {
		return false, unavailable
	}
	if source == neighbor {
		return false, nil
	}
	receipt := Path(herdrCommand("pane", "swap", "--source-pane", source, "--target-pane", neighbor), "swap")
	if Path(receipt, "changed") != true || Path(receipt, "source_pane_id") != source || Path(receipt, "target_pane_id") != neighbor {
		return false, actionFailed("Herdr could not swap those panes.")
	}
	return true, nil
}
