// Package webstate keeps what the web interface has to remember in small files
// below the data directory: login links that were not used yet, the logged-in
// sessions, and where the running server can be reached. No file holds a secret;
// of links and sessions only hashes are stored.
//
// Every access goes through an os.Root, and the directories have to be private
// ones of the current user, so that a link placed there by somebody else can
// not lead a write out of them.
package webstate
