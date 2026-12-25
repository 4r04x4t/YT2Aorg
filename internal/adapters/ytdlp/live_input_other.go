//go:build !unix

package ytdlp

// newSecondInput returns the input for the second separate format.
func newSecondInput() (liveInput, error) { return newHTTPInput() }
