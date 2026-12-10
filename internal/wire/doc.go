// Package wire connects the adapters to the use cases and the command line.
// It is the only package that knows every concrete implementation; main calls
// Deps and passes the result to cli.Execute.
package wire
