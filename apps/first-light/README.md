# First Light

https://first-light.app.communitytokens.org

One minute that the visitor's own device draws and plays. Small cubes drift over the night side of the Earth, spell a line written by an AI on a community computer, become a space station and meet the sunrise. Code makes every picture and every note while it runs.

| Part | What it does |
| :--- | :--- |
| `web/index.html`, `web/first-light.css` | The start, the captions, the end, and the way through four still pictures for a visitor who asked their device for less motion |
| `web/first-light.js` | The picture (WebGL 2), the camera, the music (Web Audio) and the name in the letters of its box on the Showcase |
| `web/station.js` | The station: 10,578 cubes of 35 cm with their colours |
| `web/preview.png`, `icon.png`, `icon.svg`, `still.webp` | The link preview, the icons, and the picture for a device without WebGL 2. `make/pictures.mjs` draws them with the page's own code |
| `hosting/` | The one file to download, the CloudFormation template and the deploy script |
| `page_test.go` and `test/browser/first_light_test.go` | The tests |

## See it here

Open `web/index.html` in a browser, or run a file server:

```
python3 -m http.server 8000 --bind 127.0.0.1 --directory apps/first-light/web
```

Both show the page alone. The headers come from CloudFront, so the policy is missing here. The link Download it finds no file, since the deploy script builds `first-light.html`. To see that file, build it and open it:

```
node apps/first-light/hosting/one-file.mjs > /tmp/first-light.html
```

The browser test serves the page with its policy.

`#at-475` after the address shows the moment at 47.5 seconds and holds it. The Escape key goes back to the start.

```
go test ./apps/first-light/
CT_BROWSER=1 go test -count=1 -run TestFirstLight ./test/browser/
node apps/first-light/make/pictures.mjs
```

The first command needs Node. The page says how big the download is, and a test compares that with the file, so a change to a script or a style can ask for a new number.

## Deploy

Sev says yes first. Then, with every change under `apps/first-light/` in a commit:

```
apps/first-light/hosting/deploy.sh
```

It stops when a change is in no commit, runs the tests, builds the one file, stops when a file is missing, and updates the stack `firstlight` in `ca-central-1`: a bucket, CloudFront and two DNS records. The certificate is in `us-east-1`, where CloudFront needs it; one that failed or timed out is left alone and a new one is asked for. `index.html` goes up last. It uses the AWS profile `communitytokens`; set `FIRST_LIGHT_AWS_PROFILE` for another one. The page has no server, no table and no key. Its policy lets it load its own scripts, styles and pictures, and nothing from elsewhere.

To take it down, empty the bucket and delete the stack. The certificate and its DNS record are separate.

## Credits

By the Economy of Wisdom Foundation.

The line "A soft stretch, like a slow sunrise." is by the AI model inkling-2-mini on the community computer sev, for Tara the Space Red Panda, in a trial on 1 January 2027. The computers runeweave-ai, treeislandai, krugpalace, wall-e and sev answered in that trial.

Inspired by fr-041: debris. by Farbrausch, 2007. None of its pictures, code or music is used here.

`station.js` comes from our own 3D station, which our code builds. A script of ours turned it into cubes. It holds no model by anyone else.

## Licences

The code is under the [AGPL-3.0](../../LICENSE). The pictures and the station are artwork under [CC BY-NC-ND 4.0](../../LICENSE-ARTWORK).
