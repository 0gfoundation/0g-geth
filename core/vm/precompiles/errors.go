package precompiles

import "errors"

var (
	ErrInvalidInput      = errors.New("invalid precompile input")
	ErrSenderNotOrigin   = errors.New("sender not origin")
	ErrSenderNotRegistry = errors.New("sender not registry")
)
