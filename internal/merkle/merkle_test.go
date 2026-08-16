package merkle

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
)

func leaves(n int) []Leaf {
	out := make([]Leaf, n)
	for i := range out {
		out[i] = Leaf{Key: fmt.Sprintf("key-%03d", i), Value: fmt.Sprintf("value-%d", i)}
	}
	return out
}

func TestProofVerifiesForEverySizeAndPosition(t *testing.T) {
	// Odd sizes are where the self-pairing branch runs, so every size from 1 to
	// 33 is exercised rather than a convenient power of two.
	for n := 1; n <= 33; n++ {
		ls := leaves(n)
		root := Root(ls)
		for i := 0; i < n; i++ {
			key := ls[i].Key
			p, err := Prove(ls, key)
			if err != nil {
				t.Fatalf("n=%d key=%s: Prove: %v", n, key, err)
			}
			if !Verify(p, root) {
				t.Fatalf("n=%d key=%s: proof did not verify", n, key)
			}
		}
	}
}

func TestProofFailsForWrongValue(t *testing.T) {
	ls := leaves(8)
	root := Root(ls)
	p, err := Prove(ls, "key-003")
	if err != nil {
		t.Fatal(err)
	}
	p.Value = "tampered"
	if Verify(p, root) {
		t.Fatal("a tampered value must not verify")
	}
}

func TestProofFailsForWrongRoot(t *testing.T) {
	ls := leaves(8)
	p, err := Prove(ls, "key-003")
	if err != nil {
		t.Fatal(err)
	}
	other := Root(leaves(9))
	if Verify(p, other) {
		t.Fatal("proof verified against the wrong root")
	}
	if Verify(p, "not-hex") {
		t.Fatal("a malformed root must not verify")
	}
}

func TestProofFailsWithFlippedDirection(t *testing.T) {
	// Direction is part of the commitment: swapping left and right must break
	// the proof, otherwise the tree is order-blind.
	ls := leaves(8)
	root := Root(ls)
	p, err := Prove(ls, "key-002")
	if err != nil {
		t.Fatal(err)
	}
	p.Path[0].Right = !p.Path[0].Right
	if Verify(p, root) {
		t.Fatal("flipping a sibling's side must invalidate the proof")
	}
}

func TestUnknownKey(t *testing.T) {
	if _, err := Prove(leaves(4), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
}

func TestRootIsOrderIndependent(t *testing.T) {
	ls := leaves(7)
	reversed := make([]Leaf, len(ls))
	for i, l := range ls {
		reversed[len(ls)-1-i] = l
	}
	if Root(ls) != Root(reversed) {
		t.Fatal("root depends on input order")
	}
}

func TestRootChangesWithAnyEdit(t *testing.T) {
	ls := leaves(5)
	base := Root(ls)

	changedValue := leaves(5)
	changedValue[2].Value = "different"
	if Root(changedValue) == base {
		t.Fatal("changing a value did not change the root")
	}

	changedKey := leaves(5)
	changedKey[2].Key = "different"
	if Root(changedKey) == base {
		t.Fatal("changing a key did not change the root")
	}

	if Root(leaves(6)) == base {
		t.Fatal("adding a leaf did not change the root")
	}
}

func TestEmptyRootIsStable(t *testing.T) {
	want := hex.EncodeToString(sha256.New().Sum(nil))
	if got := Root(nil); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if Root(nil) != Root([]Leaf{}) {
		t.Fatal("nil and empty must agree")
	}
}

func TestDomainSeparationBlocksNodeAsLeaf(t *testing.T) {
	// Without the 0x00/0x01 prefixes, a crafted "leaf" whose bytes are really
	// an internal node pair could prove membership of something never
	// committed. Check the two hash families cannot collide by construction.
	l := leafHash(Leaf{Key: "a", Value: "b"})
	n := nodeHash(l, l)
	if hex.EncodeToString(l) == hex.EncodeToString(n) {
		t.Fatal("leaf and node hashes collided")
	}
	// A single-leaf tree's root is the leaf hash itself, not a node hash.
	single := Root([]Leaf{{Key: "a", Value: "b"}})
	if single != hex.EncodeToString(l) {
		t.Fatalf("single-leaf root = %s, want the leaf hash %s", single, hex.EncodeToString(l))
	}
	if single == hex.EncodeToString(n) {
		t.Fatal("single-leaf root must not equal a node hash of itself")
	}
}

func BenchmarkProve(b *testing.B) {
	ls := leaves(1000)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := Prove(ls, "key-500"); err != nil {
			b.Fatal(err)
		}
	}
}
