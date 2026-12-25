package access

import (
	"errors"
	"strconv"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Message returns the key and the values of the text that explains an error of
// this package to a user. key is "" for every other error.
func Message(err error) (key string, args map[string]string) {
	var file *CookieError
	var input *InputError
	switch {
	case err == nil:
		return "", nil
	case errors.As(err, &file):
		return "access.cookies." + file.Code, map[string]string{"line": strconv.Itoa(file.Line)}
	case errors.As(err, &input):
		return "access.input." + input.Code, map[string]string{"value": oneLine(input.Value)}
	}
	for _, known := range messages() {
		if errors.Is(err, known.err) {
			return known.key, nil
		}
	}
	return "", nil
}

type message struct {
	err error
	key string
}

func messages() []message {
	return []message{
		{ErrSecretKey, "access.error.secret_key"},
		{ErrNotOneChannel, "access.error.not_one_channel"},
		{ErrUnknownMode, "access.error.unknown_mode"},
		{ErrAdminOnly, "access.error.admin_only"},
		{ErrConfirmationNeeded, "access.error.confirmation_needed"},
		{ErrStatement, "access.error.statement"},
		{domain.ErrSessionNotFound, "access.error.no_session"},
		{domain.ErrKeptItemNotFound, "access.error.no_kept_item"},
		{domain.ErrKeptItemDamaged, "access.error.kept_damaged"},
		{domain.ErrConfirmationNotFound, "access.error.no_confirmation"},
	}
}
