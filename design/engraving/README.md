# Source Bound engraving proofs

Originals from the National Gallery of Art, Index of American Design, public domain. Extracted from the existing Source Bound cover PDFs.

- [Lamp](https://www.nga.gov/artworks/24999), Charlotte Winter, c. 1936, accession 1943.8.12907
- [Clothes Pin](https://www.nga.gov/artworks/21510), Ralph Atkinson, c. 1938, accession 1943.8.9414

Run from the repository root to reproduce the transparent PNGs.

```sh
go run ./scripts/engrave -cut 43 design/engraving/lamp.jpg design/engraving/lamp.png
go run ./scripts/engrave -cut 20 design/engraving/peg.jpg design/engraving/peg.png
```

The script keeps the largest connected dark object on light paper. Lower the cut for pale objects, raise it to remove faint background marks. Use -ink dabe79 for gold or another six-digit RGB value. Use -pitch 10 for lines ten pixels apart or -pitch -1 for contours alone. The comparison PDF and PNG are separate layout proofs.
