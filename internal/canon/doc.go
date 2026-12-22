// Package canon is the serialization choke point: the only package in khub
// that reads or writes YAML and JSON bytes. It holds the YAML loader, whose
// one resolver types every scalar by YAML 1.2 rules, the token-splice
// writer that rewrites only the values that moved, the ruamel-shaped emitter
// in both profiles, the three JSON dialects khub emits, and the per-format
// entity and collection serializers built on them. Everything else goes
// through canon's loaders and dumpers: a second YAML or JSON library on a
// write path would quietly reshape on-disk bytes that are a contract.
package canon
