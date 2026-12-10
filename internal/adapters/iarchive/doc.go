// Package iarchive is the Internet Archive adapter. It implements
// ports.Archive with the archive.org Metadata API, the advanced search API
// and the IA-S3 upload API, writing items in the same layout tubeup does.
//
// Credentials are never logged or included in errors; values derived from
// them are redacted as "****".
package iarchive
