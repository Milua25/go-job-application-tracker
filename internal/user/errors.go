package user

import "errors"

var (
	ErrNotFound   = errors.New("user not found")
	ErrEmailInUse = errors.New("email already in use")
	ErrLastAdmin  = errors.New("cannot remove admin role from the last remaining admin")
)
