// Package route decides which way a request to a video site takes (ADR-0023). Its
// Gate is the only place that permits the use of a route, and Allowed is the whole
// policy. Uploads, look-ups on archive.org, Telegram, the web interface and updates
// have no purpose here: they never ask, and cannot.
package route
