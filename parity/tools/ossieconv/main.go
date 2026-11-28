// Command ossieconv prints the Apache Ossie ontology document that declares
// the same types as a khub-vocabulary ontology file. It is the translation
// `schema.OssieOntology` makes, written the way khub writes a layer file.
//
//	go run ./parity/tools/ossieconv presets/build-hub/ontology.yaml build-hub
//
// The second argument names the Ossie document. Without it the file's
// directory name is used.
package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/presets"
	"github.com/endgame-build/khub/internal/schema"
)

func main() {
	if len(os.Args) < 2 || len(os.Args) > 3 {
		fmt.Fprintln(os.Stderr, "usage: ossieconv <ontology.yaml> [name]")
		os.Exit(2)
	}
	text, err := convert(os.Args[1], os.Args[2:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Print(text)
}

func convert(path string, name []string) (string, error) {
	baseRaw, err := fs.ReadFile(presets.Embedded(), presets.CorePath)
	if err != nil {
		return "", err
	}
	base, err := schema.ParseDoc(presets.CorePath, string(baseRaw))
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	doc, err := schema.ParseDoc(path, string(raw))
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	docName := filepath.Base(filepath.Dir(abs))
	if len(name) == 1 {
		docName = name[0]
	}
	out, err := schema.OssieOntology(base, doc, docName)
	if err != nil {
		return "", err
	}
	return canon.DumpWide(out)
}
