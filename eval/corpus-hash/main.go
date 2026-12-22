// Command corpus-hash prints the canonical sample hash after a corpus edit.
package main

import (
	"fmt"
	"os"

	"github.com/Coff0xc/sahara/internal/evalcorpus"
)

func main() {
	dir := "eval/corpus/v1"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	samples, err := evalcorpus.LoadSamplesForHash(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	hash, err := evalcorpus.Hash(samples)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(hash)
}
