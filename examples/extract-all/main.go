package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/aoiflux/libxfat"
)

func main() {
	imagePath := flag.String("image", "", "Path to an exFAT image file")
	outDir := flag.String("out", "", "Directory where extracted files will be written; created if missing")
	optimistic := flag.Bool("optimistic", false, "Skip strict VBR offset verification")
	offset := flag.Uint64("offset", 0, "Sector offset where the exFAT volume starts")
	portable := flag.Bool("portable", false, "Refuse names Windows cannot store, on any host")
	flag.Parse()

	if *imagePath == "" || *outDir == "" {
		flag.Usage()
		os.Exit(2)
	}

	imageFile, err := os.Open(*imagePath)
	if err != nil {
		log.Fatalf("open image: %v", err)
	}
	defer imageFile.Close()

	exfat, err := libxfat.New(imageFile, *optimistic, *offset)
	if err != nil {
		log.Fatalf("parse exFAT: %v", err)
	}

	// Extraction reads the whole volume, so let Ctrl-C stop it. What has already
	// been written stays written.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	// Every entry gets a record. The ones worth a line are those not extracted
	// whole: refused, incomplete, or a directory the walk could not deliver.
	var extracted int
	err = exfat.ExtractAllFilesWithOptions(ctx, *outDir, libxfat.ExtractOptions{
		PortableNames: *portable,
		OnEntry: func(r libxfat.ExtractRecord) error {
			switch r.Outcome {
			case libxfat.OutcomeExtracted:
				extracted++
			case libxfat.OutcomeNotApplicable:
			default:
				fmt.Fprintf(os.Stderr, "%-19s %s: %v\n", r.Outcome, r.Path, r.Err)
			}
			return nil
		},
	})
	switch {
	case errors.Is(err, libxfat.ErrExtractionIncomplete):
		fmt.Printf("Extracted %d entries into %s; %v\n", extracted, *outDir, err)
		os.Exit(1)
	case err != nil:
		log.Fatalf("extract files: %v", err)
	}

	fmt.Printf("Extracted %d entries into %s\n", extracted, *outDir)
}
