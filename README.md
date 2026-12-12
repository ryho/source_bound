# source_bound
Takes GitHub repos and turns them into OCR-able printed books

## First milestone

This prototype prints one short file on a US Letter page and recovers it
offline from an upright, full-page raster scan. The page includes the visible
source, a character reference for the OCR reader, and the SHA-256 of the
original bytes. Recovery verifies the checksum before writing the output.

Build the standalone CLI with Go 1.26 or later. The first build downloads
the Go modules. Rendering and recovery run offline using the compiled binary
and its embedded font. Install Poppler for the simulated scan and integration
tests.

```sh
go build -o sourcebound .
./sourcebound render examples/greeting.go proof.pdf
pdftoppm -singlefile -r 300 -png proof.pdf scan
./sourcebound recover scan.png recovered.go.txt
cmp examples/greeting.go recovered.go.txt
go test ./...
```

The recovery input is a raster image, such as PNG, JPEG, or TIFF. The tests
check that a scan of the original Python-generated SB1 proof still recovers
its exact bytes with the Go reader.

For a physical trial, print the PDF on US Letter at actual size, scan the whole
sheet upright at 300 DPI in grayscale, and pass the image to the same recovery
command. The pilot assumes the page edges align with the image edges. Camera
perspective, cropped or skewed scans, and multi-page files are future work.

## Pilot page format (SB1)

Coordinates are in PDF points from the top left of a 612 by 792 point page.
All machine-read rows start at x=50 with 64 cells, 8 points wide and 16 high.
At y=102 the header gives the format ID and number of source rows, separated
by a space. Source rows begin at y=136. There are at most 26 rows, including
the final empty row when a file ends with a newline. Oversized files are
rejected before rendering. The title is a display label. The person recovering
the file chooses the output path.

Split the bytes at LF to obtain the rows. Within each row, literal backslashes
are doubled, tabs become `\t`, CR becomes `\r`, and each trailing space
becomes `\s`. Other bytes outside printable ASCII become `\xhh` (lowercase
hex). Internal spaces occupy blank cells. After reading, trim unused blank
cells at the right edge, reverse the escapes, and join rows with LF.

Rows at y=608 and 624 contain the printable ASCII characters 32 through 126
in order, starting a new row after the first 64. These glyphs are the OCR
templates. The row at y=678 contains the lowercase hexadecimal SHA-256 of the
original file. A mismatch means the recovery failed.
