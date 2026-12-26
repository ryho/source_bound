# Source Bound color cutouts

National Gallery of Art, Index of American Design. Public domain artwork. The originals folder contains the source images used in these proofs at the retrieved resolutions.

- [Toy Horse by Mina Lowry](https://www.nga.gov/artworks/29039-toy-horse) — horse
- [Weather Vane - Cock by Selma Sandler](https://www.nga.gov/artworks/28261-weather-vane-cock) — rooster
- [Decoy Duck by Harriette Gale](https://www.nga.gov/artworks/21724-decoy-duck) — duck
- [Pitcher by Mina Lowry](https://www.nga.gov/artworks/17400-pitcher) — pitcher
- [Toy Locomotive by John Hall](https://www.nga.gov/artworks/29344-toy-locomotive) — train
- [Chair (Samuel Chase) by James Fisher](https://www.nga.gov/artworks/16503-chair-samuel-chase) — chair
- [Utility Box by Christabel Scrymser](https://www.nga.gov/artworks/20089-utility-box) — box
- [Boot Shop Sign by Alice Stearns](https://www.nga.gov/artworks/28497-boot-shop-sign) — boot

Run from the repository root to regenerate the transparent PNG files. The contact sheets and cover layouts are separate proofs.

```sh
d=design/cutouts
go run ./scripts/engrave -cutout -cut 43 $d/originals/horse.jpg $d/horse.png
go run ./scripts/engrave -cutout -cut 65 $d/originals/rooster.jpg $d/rooster.png
go run ./scripts/engrave -cutout -cut 48 $d/originals/duck.jpg $d/duck.png
go run ./scripts/engrave -cutout -cut 42 $d/originals/pitcher.jpg $d/pitcher.png
go run ./scripts/engrave -cutout -cut 31 -fill 35 $d/originals/train.png $d/train.png
go run ./scripts/engrave -cutout -cut 40 $d/originals/chair.jpg $d/chair.png
go run ./scripts/engrave -cutout -cut 5 $d/originals/box.png $d/box.png
go run ./scripts/engrave -cutout -cut 43 $d/originals/boot.jpg $d/boot.png
```
