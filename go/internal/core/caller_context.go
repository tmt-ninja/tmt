package core

// CallerContextSnapshot is the content-free request summary and optional role
// of a stored caller binding. The caller still verifies the live endpoint.
type CallerContextSnapshot struct {
	Identity      Identity
	Binding       Binding
	Role          *string
	RoleTruncated bool
	Originated    uint64
	Incoming      uint64
}
