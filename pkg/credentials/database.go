package credentials

import "context"

// GetOptions represents options for a Database lookup.
type GetOptions struct {
	// AllowFallback indicates whether a lookup that finds no credentials of a
	// Project's own may fall back to credentials that are not the Project's own:
	// those stored in the shared resources namespace and, for credential
	// providers backed by a cloud identity, the controller's own identity.
	//
	// The zero value does not permit fallback, and neither do nil options. That
	// is the only safe choice for any caller that may expose the credentials it
	// obtains to a Project's users, as fallback credentials are shared by all
	// Projects and their values must never be revealed to the users of any one
	// of them. Only callers that use
	// credentials internally, without exposing their values, should set this to
	// true.
	AllowFallback bool
}

// Database is an interface for a Credentials store.
type Database interface {
	Get(
		ctx context.Context,
		namespace string,
		credType Type,
		repo string,
		opts *GetOptions,
	) (*Credentials, error)
}

// FakeDB is a mock implementation of the Database interface that is used to
// facilitate unit testing.
type FakeDB struct {
	GetFn func(
		ctx context.Context,
		namespace string,
		credType Type,
		repo string,
		opts *GetOptions,
	) (*Credentials, error)
}

func (f *FakeDB) Get(
	ctx context.Context,
	namespace string,
	credType Type,
	repo string,
	opts *GetOptions,
) (*Credentials, error) {
	if f.GetFn == nil {
		return nil, nil
	}
	return f.GetFn(ctx, namespace, credType, repo, opts)
}
