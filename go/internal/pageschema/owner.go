package colabschema

// PageOwner is the one agent of a page: who it belongs to in Work and who gets
// its new questions, comments and Chat. A page from before #9439 may hold a
// creator or a creation recipient instead; both read as the owner until the
// first owner write removes them (setOwner). It is display and routing data,
// never authority.
func PageOwner(meta fieldsMap) fieldsMap {
	if owner := obj(meta["owner"]); owner != nil {
		return owner
	}
	if agent := obj(obj(meta["creator"])["agent"]); agent != nil {
		return agent
	}
	id := stringOf(obj(meta["creationRecipient"])["agentId"])
	if id == "" {
		return nil
	}
	name := stringOf(meta["originalAuthor"])
	if name == "" {
		name = id
	}
	return fieldsMap{"id": id, "name": name}
}

// setOwner writes the owner, or none, as the page's only answer.
func setOwner(meta fieldsMap, owner any) {
	put(meta, "owner", owner)
	delete(meta, "creator")
	delete(meta, "creationRecipient")
}
