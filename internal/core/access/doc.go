// Package access decides what may happen with a video that is not simply open to
// everybody, and manages the login sessions that reach such videos.
//
// Decide is the policy: a pure function of what the site says about a video,
// what the request was allowed to see, and what an administrator has chosen.
// Everything that archives, records, previews or observes asks it, so that there
// is one answer. Visit applies it to the requests for a video and picks a
// session where one is needed. Sessions, Vault, Choices and Kept are the use cases
// behind the commands.
//
// Two rules hold everywhere (ADR-0018): a video that is not for everybody goes
// to archive.org only with a recorded confirmation, and a missing answer never
// opens what was closed.
package access
