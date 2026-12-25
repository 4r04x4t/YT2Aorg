package app

import (
	"errors"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

var (
	// ErrNoActor reports a use case that was called on behalf of nobody.
	ErrNoActor = errors.New("nobody is logged in")
	// ErrAdminOnly reports a use case that only an administrator may use.
	ErrAdminOnly = errors.New("only an administrator may do this")
)

// Actor is the person on whose behalf something happens. The zero value may do
// nothing.
type Actor struct {
	userID int64
	admin  bool
	valid  bool
}

// LocalAdmin is whoever proved access to the server itself, for example with a
// login link from its command line. Like the jobs of the command line, theirs
// belong to user 0.
func LocalAdmin() Actor { return Actor{admin: true, valid: true} }

// NewActor returns the actor for a configured user. A user without an ID is an
// error, because ID 0 stands for the local administrator.
func NewActor(userID int64, admin bool) (Actor, error) {
	if userID <= 0 {
		return Actor{}, fmt.Errorf("user ID %d must be positive", userID)
	}
	return Actor{userID: userID, admin: admin, valid: true}, nil
}

// UserID is the ID that new jobs and channels get; 0 for the local
// administrator.
func (a Actor) UserID() int64 { return a.userID }

// Admin reports whether the actor may see and change everything.
func (a Actor) Admin() bool { return a.valid && a.admin }

// Local reports the local administrator.
func (a Actor) Local() bool { return a.valid && a.userID == 0 }

// MayManage reports whether the actor may see and change what belongs to owner.
func (a Actor) MayManage(owner int64) bool {
	return a.valid && (a.admin || (a.userID != 0 && a.userID == owner))
}

// visitor is the person whose login sessions may be used; nobody for an actor that
// is not valid.
func (a Actor) visitor() access.Visitor {
	if !a.valid {
		return access.Visitor{}
	}
	return access.Visitor{Owner: domain.OwnerOf(a.userID)}
}

func (a Actor) check() error {
	if !a.valid {
		return ErrNoActor
	}
	return nil
}

func (a Actor) checkAdmin() error {
	if err := a.check(); err != nil {
		return err
	}
	if !a.admin {
		return ErrAdminOnly
	}
	return nil
}
