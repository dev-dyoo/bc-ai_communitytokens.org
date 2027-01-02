# The box of First Light

`draw.py` draws the box for the Showcase, its preview, the scenes and the window in the repository's README, from
the film's own script. `plates.mjs` takes the pictures for it in Chrome, with a camera of our own. It needs Node,
Google Chrome, Python 3 with Pillow and numpy, and gives the same files on each run:

```sh
python3 apps/first-light/art/draw.py
go test ./web/ ./docs/ -run 'Entr|Film|Showcase|Preview|Readme'
```

It writes `web/img/showcase/first-light-*` and `docs/img/first-light.webp`. Run it after a change of the film's look,
of the station, or of the colours and the short line in `web/entries.json`, and look at the pictures.
