// Package merkle builds the tree behind a snapshot root and the proofs that
// let one leaf be checked against it.
//
// It is internal because the tree shape is a commitment format, not an API:
// callers should depend on "this leaf is in that root", not on how the levels
// were paired. Isolating it also means the domain separation gets tested
// directly, which is where these things go wrong.
package merkle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
)

// ErrNotFound means the requested leaf is not in the tree.
var ErrNotFound = errors.New("merkle: leaf not in tree")

// Leaf is one committed entry.
type Leaf struct {
	Key   string
	Value string
}

// Step is one hop up the tree during proof verification.
type Step struct {
	// Hash is the sibling to combine with.
	Hash []byte
	// Right reports whether the sibling sits on the right.
	Right bool
}

// Proof shows that a leaf belongs to a root.
type Proof struct {
	Key   string
	Value string
	Path  []Step
}

// leafHash is domain-separated with 0x00 and internal nodes with 0x01, so a
// leaf digest can never be presented as an internal node. Without that
// separation an attacker can craft a "leaf" whose bytes are really a node pair
// and prove membership of something that was never committed.
func leafHash(l Leaf) []byte {
	h := sha256.New()
	h.Write([]byte{0x00})
	h.Write([]byte(l.Key))
	h.Write([]byte{0x00})
	h.Write([]byte(l.Value))
	return h.Sum(nil)
}

func nodeHash(left, right []byte) []byte {
	h := sha256.New()
	h.Write([]byte{0x01})
	h.Write(left)
	h.Write(right)
	return h.Sum(nil)
}

// sortLeaves orders by key so two builders holding the same facts agree,
// whatever order the facts arrived in.
func sortLeaves(leaves []Leaf) []Leaf {
	out := append([]Leaf(nil), leaves...)
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Root returns the tree root as hex. An empty set hashes to the empty SHA-256,
// which keeps "nothing committed" a stable, comparable value rather than an
// error case every caller has to handle.
func Root(leaves []Leaf) string {
	if len(leaves) == 0 {
		return hex.EncodeToString(sha256.New().Sum(nil))
	}
	level := levelHashes(sortLeaves(leaves))
	for len(level) > 1 {
		level = nextLevel(level)
	}
	return hex.EncodeToString(level[0])
}

func levelHashes(sorted []Leaf) [][]byte {
	out := make([][]byte, len(sorted))
	for i, l := range sorted {
		out[i] = leafHash(l)
	}
	return out
}

func nextLevel(level [][]byte) [][]byte {
	next := make([][]byte, 0, (len(level)+1)/2)
	for i := 0; i < len(level); i += 2 {
		if i+1 < len(level) {
			next = append(next, nodeHash(level[i], level[i+1]))
		} else {
			// An odd node is paired with itself. Safe here only because the
			// leaf/node prefixes stop the duplicate from being confused with a
			// genuine pair.
			next = append(next, nodeHash(level[i], level[i]))
		}
	}
	return next
}

// Prove builds an inclusion proof for one key.
func Prove(leaves []Leaf, key string) (Proof, error) {
	sorted := sortLeaves(leaves)
	idx := -1
	for i, l := range sorted {
		if l.Key == key {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Proof{}, ErrNotFound
	}

	proof := Proof{Key: key, Value: sorted[idx].Value}
	level := levelHashes(sorted)
	pos := idx
	for len(level) > 1 {
		sibling := pos ^ 1
		if sibling >= len(level) {
			sibling = pos // odd node paired with itself
		}
		// sibling >= pos covers both cases: a genuine right sibling, and an odd
		// node paired with itself, where nextLevel puts the duplicate on the
		// right.
		proof.Path = append(proof.Path, Step{
			Hash:  append([]byte(nil), level[sibling]...),
			Right: sibling >= pos,
		})
		level = nextLevel(level)
		pos /= 2
	}
	return proof, nil
}

// Verify checks a proof against a hex root.
func Verify(p Proof, root string) bool {
	want, err := hex.DecodeString(root)
	if err != nil {
		return false
	}
	cur := leafHash(Leaf{Key: p.Key, Value: p.Value})
	for _, step := range p.Path {
		if step.Right {
			cur = nodeHash(cur, step.Hash)
		} else {
			cur = nodeHash(step.Hash, cur)
		}
	}
	return bytes.Equal(cur, want)
}
