#!/usr/bin/env python3
"""Build the bundled cover catalog from NGA's CC0 objects/published_images CSVs.

Download both CSVs from https://github.com/NationalGalleryOfArt/opendata/tree/main/data
then run: python3 scripts/build-nga-catalog.py objects.csv published_images.csv
Only primary, open-access images in the Index of American Design are included.
"""
import csv
import gzip
import json
from pathlib import Path
import sys

csv.field_size_limit(16 * 1024 * 1024)
with open(sys.argv[1], newline='', encoding='utf-8-sig') as stream:
    objects = {row['objectid']: row for row in csv.DictReader(stream)
               if row['classification'] == 'Index of American Design'
               and row['accessioned'] == '1' and row['isvirtual'] == '0'}
catalog = {}
with open(sys.argv[2], newline='', encoding='utf-8-sig') as stream:
    for row in csv.DictReader(stream):
        obj = objects.get(row['depictstmsobjectid'])
        if not obj or row['openaccess'] != '1' or row['viewtype'] != 'primary':
            continue
        if min(int(row['width']), int(row['height'])) < 900:
            continue
        if row['iiifurl'] != 'https://api.nga.gov/iiif/' + row['uuid']:
            continue
        catalog.setdefault(obj['objectid'], {
            'id': obj['objectid'], 'image': row['uuid'], 'title': obj['title'],
            'artist': obj['attribution'], 'date': obj['displaydate'],
            'accession': obj['accessionnum'],
        })
if not catalog:
    raise SystemExit('No eligible images found; existing catalog was not changed')
output = Path(__file__).resolve().parent.parent / 'assets' / 'nga-index.json.gz'
output.parent.mkdir(exist_ok=True)
data = json.dumps(sorted(catalog.values(), key=lambda item: int(item['id'])),
                  ensure_ascii=False, separators=(',', ':')).encode()
output.write_bytes(gzip.compress(data, mtime=0))
print(f'Wrote {len(catalog)} eligible artworks ({output.stat().st_size} bytes)')
