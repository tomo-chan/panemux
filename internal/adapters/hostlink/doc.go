// Package hostlink implements host observation behind internal/ports: fixed
// collection scripts on local and SSH hosts, line-protocol reading, and the
// asynchronous agent CLI probe cache. Vendor formats remain in the collection
// drivers; this adapter only invokes their collection ports.
package hostlink
