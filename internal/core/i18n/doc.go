// Package i18n holds the message catalogs of YT2Aorg and looks up
// user-facing text in the user's language.
//
// Catalogs are flat JSON objects under locales/, embedded into the binary: one
// file per language (en.json, hu.json, …) and, for a larger topic, one more
// (en.problems.json explains why a job stopped or waits). A key may stand in
// only one file of a language. Keys are dotted names such
// as "archive.skipped"; values may contain named placeholders like {url} that
// T and N replace with the given arguments. Plural messages use the suffixes
// ".one" and ".other" on the key and are looked up with N.
//
// Lookup never fails: a key missing in the requested language falls back to
// English, and a key missing in English is returned as is, so a gap in a
// catalog shows up as a visible key instead of an empty message.
package i18n
