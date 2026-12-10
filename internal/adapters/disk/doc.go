// Package disk reports free disk space for a directory. It implements
// ports.DiskSpace on Linux, macOS and FreeBSD (statfs) and on Windows
// (GetDiskFreeSpaceEx). The size guard (D6) uses it to decide whether a video
// fits before it is downloaded.
package disk
