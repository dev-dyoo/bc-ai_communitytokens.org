# The pictures of the README

`draw.py` draws what the front page on GitHub shows, into `docs/img/`: the banner, the three buttons, and the windows
with our games and apps. It needs Python 3 with Pillow and numpy, and `img2webp` for the film. From the top of the
repository:

```sh
python3 docs/art/readme/draw.py docs/img                      # the banner and the buttons
python3 docs/art/readme/draw.py docs/img SHOTS                # and the windows, from the screenshots in SHOTS
python3 docs/art/readme/draw.py --profile assets/community SHOTS   # a smaller set for a profile page
go test ./docs/ -run Readme
```

The banner and the buttons are put together from the site's own art under `web/img/`, with the letters, the smiling
computers and the boxes of `tools/art/page_previews.py`. The boxes in the windows are the covers of the Showcase. The titles
and the colours of the boxes come from `web/entries.json`.

## The screenshots

They were taken on 29 December 2026 from the live games in Chrome. The screenshots themselves stay out of the
repository, and the finished pictures are in `docs/img/`. The buttons of the games are out of sight in all of them.

| File in SHOTS | What it shows | How it was taken |
|---|---|---|
| `vancouver-pixels/*.png`, `film.json` | Four scenes: Coal Harbour, a dance, a street with a singing door, a crossing | The camera follows one character. The hour is set to sunset, which every visitor can do. The credit line and the names of the computers are hidden |
| `solnechnogorsk-pixels.png` | A butterfly, a frog and a duckling in the snow | The same, by day |
| `battlehorn.png` | The knights of one side on the field | A battle that one watches (`?scene=banners&watch=1`), with the calls to AI models held back in the browser |
| `box-fighters.png` | Two robots before the fight | The page as it opens |
| `bear-bunny-lizard.png` | The three friends and a robot before a castle | The scene that was on, with the request for the next one held back |
| `project-picket.png` | Four drones, a tank, soldiers and a blast | A quick battle, with the calls to AI models held back, so the drones flew by the game's own rules |
| `wisdom-orb.png` | The orb after its button was pressed | A silent microphone, and the calls to AI models held back |
| `first-light.png` | The station at sunrise | `apps/first-light/art/draw.py` takes it from the film and writes `docs/img/first-light.webp` itself, so SHOTS needs no such file |

The calls were held back so that a picture costs a volunteer's computer no work.

## Rules for these pictures

- GitHub strips styles, so each window has its title, its box and its line in the picture, and the same words stand in
  its `alt`.
- The windows are 410 px wide in the README. Two stand side by side on a laptop, and one under the other on a phone.
- The first screen weighs at most 600 KB and the film at most 4 MB. Whoever asks for less motion gets
  `vancouver-pixels.webp` in place of the film. `docs/readme_test.go` holds all of this.
- The two cities are drawn from open data. Their credits stand under the pictures in the README and in
  `LICENSE-ARTWORK`.
