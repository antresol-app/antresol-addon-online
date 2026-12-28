// Command helperblock prints a compose file with the service block «Online»
// gives the admin for Lampac (antresol-addon.json's helper), for the check in
// .github/workflows/lampac.yml: the container runs there as it will at home.
//
//	go run ./tools/helperblock [-tag 1.93.2] [-print-tag]
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/antresol-app/antresol/addonkit"
)

func main() {
	tag := flag.String("tag", "", "another version of the image")
	printTag := flag.Bool("print-tag", false, "print the manifest's version only")
	flag.Parse()
	manifest, err := os.ReadFile("antresol-addon.json")
	if err != nil {
		log.Fatal(err)
	}
	hs, err := addonkit.HelpersFromManifest(manifest)
	if err != nil || len(hs) != 1 {
		log.Fatal("one helper expected in antresol-addon.json: ", err)
	}
	h := hs[0]
	i := strings.LastIndex(h.Image, ":")
	if i < 0 {
		log.Fatal("the helper's image has no version")
	}
	if *printTag {
		fmt.Println(h.Image[i+1:])
		return
	}
	if *tag != "" {
		h.Image = h.Image[:i+1] + *tag
	}
	if err := h.Valid(); err != nil {
		log.Fatal(err)
	}
	fmt.Print("services:\n" + h.Compose())
}
