// Package store implements the task record and summary persistence ports as
// JSON files on the panemux host. It owns the files' formats and write
// discipline; the caller owns which agents the records may be served for and
// which sessions a summary source accepts.
package store
