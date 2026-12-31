# The steward's desk

Date: 28 December 2026. Status: built in the same change, which the last section compares with this text. The decision record is ADR 0090.
It builds on ADR 0077, 0078 and 0061, and on ADR 0088 where an entry may be a book, a film or music.

## What Sev asked for

28 December 2026, after the first outside maker sent a game and nobody was told:

- "send me alerts and add alerts in a separate work tree to my email address."
- "everything should be done remotely from the phone or any device. I should be able to approve and
  then start the pipeline to deploy the game remotely and create a nice box for it as well and feature."

The maker hosts the game, so an approval is the whole deploy: the box shows at the next request. This
design gives Sev a mail when something waits, and a page on the phone that shows the box, dresses it,
decides, and puts it in front.

## The choices in short

| Part | Choice |
|---|---|
| Alerts | The gateway writes a mail into a folder. A small unit beside it posts the mail to one SNS topic with an email subscription |
| How the desk knows Sev | A passkey, registered with a code from the terminal. The link in the mail opens the page and carries no power |
| Where the desk stands | `steward.communitytokens.org`, an origin of its own, on the hub alone |
| Undo | 30 minutes for approve, ask, decline and take down, kept in the database |
| The box | Drawn on the server at approval, from automatic values that Sev may change |
| In front | One press, 14 days unless Sev picks another end, with the big box as a tick |

## 1. Alerts

### Which way the mail goes

| Way | What Sev does once | Cost | Text and links | Spam | What the server may do |
|---|---|---|---|---|---|
| **SNS with an email subscription** (picked) | Copies one link out of a mail from AWS | US$2 for 100,000 mails after the first 1,000 a month | Plain text in UTF-8 of up to 256 KiB, sent as written. SNS adds a footer with a link that ends the subscription | AWS sends it from an address of its own | `sns:Publish` to one topic |
| SES from a verified address | Presses a link, and the domain needs DKIM records | US$0.10 for 1,000 mails | HTML with a button, our own sender name | Good once DKIM is set; poor when the sender is a mailbox at another provider | `ses:SendEmail`, held to one recipient |
| SMTP with an account's app password | Makes the password | Free | HTML | Good | Holds a password that sends as Sev |
| An issue on GitHub | Nothing new | Free | Good | Good | Holds a token, and the issue is public |
| Web push from the desk | Allows notices | Free | A title and a line | None | Speaks with Apple's and Google's servers |

SNS asks the least of Sev and gives the server the smallest power. SES in its sandbox would do too,
since it sends to verified addresses alone. It is the next step if the plain mail proves too plain: the
unit changes its one request, and the rest stays.

The SNS prices come from an AWS FAQ page, since the pricing page did not show them on 28 December. The SES
price is from memory. A few mails a day cost next to nothing either way.

Whether the mail lands in the inbox can be seen only once it is sent. So the desk has a button, "Send me a
test mail", and the setup ends with it.

### The mail folder and its unit

The gateway stays on loopback (`IPAddressAllow=localhost`). It writes each mail as one file into
`/var/lib/ct-alert/out`, through a rename, as mail servers do with their spool. The first line is the
subject, then an empty line, then the text.

- `ct-alert.timer` starts `ct-alert.service` each minute, with `AccuracySec=1s`.
- The service has `ConditionDirectoryNotEmpty=/var/lib/ct-alert/out`, so an empty folder starts no
  program. `LogLevelMax=notice` keeps those minutes out of the journal.
- `ct-alert.sh` follows `ct-backup.sh`: it reads the role through IMDSv2, hands the credentials to
  `curl --aws-sigv4` on standard input, and posts `Action=Publish` with the subject and the text read from
  files. A 200 deletes the file. A lost connection, 429 or 5xx leaves it for the next minute. Any other
  answer moves the file to `/var/lib/ct-alert/refused` and fails the unit. (Built finer: see the end.) The log gets the HTTP status and
  AWS's error code alone.
- The unit has `InaccessiblePaths=` for `/var/lib/ct` and `/var/lib/ct-backup`, as `ct-beacon.service` has
  for the first. The program that reaches the internet never sees the database.
- `ct-gateway.service` gains `ReadWritePaths=-/var/lib/ct-alert`. When the folder is missing the gateway logs
  it once and the desk says that mails are off.

Another way was a unit that opens the database each minute and composes the mail itself, as `ct-backup` opens
it. That puts key hashes within reach of a program on the internet, and opens SQLite 1,440 times a day.

### When a mail goes

The rules and their names come from Prometheus Alertmanager, which has solved the same question for years.

| Rule | Value | Effect |
|---|---|---|
| `group_wait` | 30 seconds after the first version that is new | A burst makes one mail. With the gateway's look every 10 seconds and the timer, the mail leaves within 100 seconds |
| `group_interval` | 15 minutes after the last mail | What comes meanwhile waits for one mail together |
| Ceiling | 12 mails in any 24 hours, reminders included | The twelfth says that more may wait and when mails go on |
| `repeat_interval` | 24 hours, once | One reminder for a version that still waits, all of them in one mail |

One mail names at most five entries and counts the rest. A version that its maker takes down or replaces
before the mail goes is left out. The queue's own limits stand: 3 waiting for a key, 5 for an address, 100
in all.

`showcase_alerts` holds a version's REVISION with the times of its mail and its reminder. A version without
a row has had no mail. So what arrived while an older release ran gets its mail after the next deploy.

### What the mail says

The subject holds our own words alone: "Community Tokens Showcase: a new game waits". SNS takes fewer than
100 letters without line breaks.

```
A new game waits for you on the Showcase.

Look at it and decide:
https://steward.communitytokens.org/e/rev_EXAMPLE

New game. It costs nothing, the maker says. The maker claims no community computers.
Check: the title mixes alphabets.

What the maker typed. Links in it are broken on purpose:
> Title: Moon Garden
> By: Example Studio
> Line: Grow a garden on the moon.
> Opens: https[:]//example[.]org/play

Opening the link decides nothing. A device that is not signed in asks for your passkey.
```

- Our words and our one link come first. The maker's words stand below, each line behind `>`, as mail quotes
  another person.
- Mail programs make a link of anything that looks like one, in plain text too. So the maker's words are
  defanged as security teams do it: `.` between letters becomes `[.]`, `://` becomes `[:]//` and `@`
  becomes `[@]`. The full stops of other scripts (U+3002, U+FF0E, U+FF61) count as `.`.
- `cleanEntryLine` and `asciiAddress` clean the words again, as for the terminal's queue. A mail leaves out how
  the thing was made, which may run to 2,000 letters. The desk has it.
- The checks are those of `showcase-queue`: mixed alphabets, letters that the checks do not know, a changed
  address, a strip that would drop. Both read them from one function.

## 2. The desk, and how it knows Sev

### Four ways compared

| | A link in the mail that decides | **A passkey** (picked) | An admin key typed in | Signing in with Google or GitHub |
|---|---|---|---|---|
| Sev on the phone | One press | One press and a look at the phone | Finds and pastes a key | A redirect |
| Another device | Opens the mail there | The passkey syncs, or the phone scans a code | Pastes the key there | Signs in there |
| A thief of one mail | Approves that entry | Gets a page that asks for a passkey | Gets nothing | Gets nothing |
| A false page that looks like ours | Nothing to steal | Gets nothing: the passkey answers our host alone | Gets the key | May get the account |
| After the decision: undo, take down, feature | Needs a longer life or another way in | Works | Works | Works |
| Set up | None | One code from the terminal | A key to keep safe | The gateway would have to call out |

The passkey asks for one glance at the phone and takes every power out of the mail. The mail may then pass
through SNS, a mail program and a scanner without a secret in it. A link that decides would be a second way in
to keep safe, so there is none.

### The passkey

- WebAuthn, through `github.com/go-webauthn/webauthn` (v0.18.2, September 2026, BSD-3-Clause). It brings nine
  modules, of which the TPM and JWT ones serve attestation that we do not ask for. A check of our own with Go's
  library alone would be some 150 lines of security code to answer for.
- The host is `steward.communitytokens.org`. The relying party's ID is that host, so a page on a box's host or
  on `*.app.communitytokens.org` cannot ask for the passkey. With the ID `communitytokens.org` it could ask,
  and only the check of the origin would stand in between.
- Passkeys are discoverable, so there is no name to type. User verification is required: a face, a finger or the
  phone's code. Attestation is `none`.
- A challenge works once, for 5 minutes, and belongs to a cookie. An address may have 10 open and all together
  1,000, with the oldest leaving first. An address has 20 tries a minute.

**Registering.** Sev runs `deploy/admin.sh desk-code "Sev's phone"` in a terminal and gets a code like the one
that enrolment uses, two letters longer: XXXX-XXXX, for 10 minutes, stored as a hash. On the phone Sev opens
`steward.communitytokens.org/register`, types it and says yes to the passkey. Each new passkey needs a new code
from the terminal, so a stolen session cannot make itself a lasting key.

**Signing in.** The link opens the desk. Without a session it shows one button, "Open with my passkey", and then
goes on to the entry. The session is 32 random bytes in the cookie `__Host-desk` (Secure, HttpOnly,
SameSite=Lax). It lasts for 30 days after its last use, so most mails lead straight to the box. The database has
its hash, and writes the time anew once a day at most. `Lax` lets a link from a mail program find it. "Sign out" ends the
session of that device, and `desk-close` ends all, at once. Taking an entry down asks for no second look at the phone, since
Undo brings it back for 30 minutes. A new passkey needs a code from the terminal.

**A lost phone.** `desk-passkey-remove ID` ends the passkey and its sessions at once. The admin commands work
without any passkey.

### What keeps the desk apart

- A host of its own means an origin of its own. The site's pages, its analytics frame and the pages that volunteers
  publish stand on other origins and cannot read the desk. `steward` is reserved already, so no box holds it.
- The hub answers this host with `--showcase-entries` alone, in `ServeHTTP` before box names are read, and
  `tlsAsk` allows its certificate then. Every other gateway answers as for a box that does not exist. DNS needs no
  change: `*.communitytokens.org` covers it.
- The host serves the desk, its style and script, and the pictures and fonts of the showcase. `/api/`, `/v1/`, `/mcp`
  and the site's pages are absent there.
- The desk's code gets an interface with the showcase's methods alone. Keys, boxes, invites and settings are out of
  its reach by type. ADR 0003 keeps admin powers off the web, and this is the one exception.
- A press is a POST. Go's `http.CrossOriginProtection` checks it, and the desk also asks for
  `Sec-Fetch-Site: same-origin`. Boxes are on the same site, so `SameSite` alone would let their pages send one.
- A GET changes nothing. A mail program, a scanner or a preview that opens the link sees the page that asks for a
  passkey, whether or not the version exists.
- The policy is `default-src 'none'` with `'self'` for style, script, pictures, fonts, frames and forms. Pages go out
  with `Cache-Control: no-store`, `Referrer-Policy: no-referrer` and `X-Robots-Tag: noindex`. The desk has no
  analytics. The Caddyfile's log filter also deletes `Cookie`.

### What each thief gets

| Who holds what | What they can do |
|---|---|
| One mail | Read the maker's words |
| The whole mailbox | The same for each mail |
| An open session, until 30 days pass without use | Approve, decline, dress, feature and take down entries. Sev undoes it, and `desk-close` ends all sessions |
| The server's role | Send Sev mails of any text, and add files to the backup bucket (ADR 0061) |
| A maker's key | What it could do before |

## 3. What the desk does

### The pages

| Address | What it is |
|---|---|
| `/` | What waits, the oldest first; what is on the shelf; the decisions that can still be undone; the state of the mails |
| `/e/REVISION` | One version, to look at, dress and decide |
| `/n/NAME` | One live entry: share, put in front, dress again, take down |
| `/register`, `/sign-in` | The passkey |

### One version, on a phone

Sev, 28 December: "the approval should be simple." So the first screen after the mail's link has three things: the box,
"Open the game" and Approve. It fits the 390 by 664 pixels that Safari leaves of an iPhone's screen, and
`TestDeskFirstScreen` holds it to these words: "New game by Ada", "Play the game", "Approve". Everything else waits below.

What asks for a second look stands above the box: a newer version, each check, a claim of community computers, the other links
of a new entry, and what a change to a live entry changes. Each has one short sentence.

1. **The box** on its lit shelf. Below it stand four ways to look: Phone, Laptop, Its page, and since ADR 0101 its Premiere as it
   stands at the end of the opening. Each is a frame with the shelf or the page, written by the templates of `/showcase` and `/showcase/{name}`, at 390 or 1440 pixels. What Sev sees
   is what visitors will. The frames run no scripts, and their links lead nowhere.
2. **The bar at the foot of the screen**: Open the game, in a new tab with `noopener noreferrer`, and Approve, the largest,
   under the right thumb. The word on the first follows the category. The bar stays there as the page scrolls. On a laptop it has
   Decline and Ask for a change too.
3. **The other links** of a book or a film (ADR 0088), the picture as it was sent, then **Decline** and **Ask for a change**.
4. **The slip**: who sent it and when, where it and its two other links open, what it costs, whether the maker claims community computers,
   and how it was made. For a change to a live entry, the slip shows the old and the new
   words side by side where they differ.
5. **Dress the box**, closed on a phone with its values in the bar, open on a laptop.
6. **Look before you decide**: the four checks of `docs/operations.md`. The ticks help Sev keep count and block
   nothing. Below them stands "I saw it call community computers. Give it the lime strip."

Ask and Decline open a sheet with a few ready reasons to press and change, and a box for 500 letters. The maker
reads the reason with their key.

Every button is at least 44 pixels high. The pages work without a script, the passkey excepted: each choice is a
form. With the script, a choice shows at once and the picture can be dragged.

A press carries the REVISION and the look that Sev saw. When the maker sent a newer version meanwhile, the desk
shows that one and says so, as `DecideShowcaseEntry` already refuses the older one.

### After a decision

Approved: the link to share with Copy and Share, See it on the shelf, Undo, Put it in front, Dress it again, Take it
down. Declined, asked or taken down: the reason, and Undo.

**Undo** puts back what stood before, for 30 minutes. There is no "are you sure" before a press, since Undo does
that job better. A decision drops pictures, so `showcase_undo` keeps what it dropped: the rows as they were, the
replaced live version's cover and look among them. The gateway deletes each row after 30 minutes. Undo works in one
transaction and refuses when the maker changed or removed the entry since.

This changes a promise. The Security and Privacy page says that a declined picture "goes at once". It becomes
"within 30 minutes". For a picture that should go now, the desk has "Forget it now" beside Undo.

| Choice for Undo | Why it was picked or left |
|---|---|
| **In the database for 30 minutes** (picked) | The terminal and the desk share it, and it survives a deploy |
| In the gateway's memory | The promise would stand as it is, but the terminal is another process and a deploy loses it |
| Hold each decision back for some seconds, as mail programs do | An approval would show late, and a closed phone would leave it unclear |

## 4. A nice box

### What is drawn

At approval the gateway draws the cover from the maker's picture: the crop, a band of dusk, the title in letters of
the site's pixel font. The result is again 720x960 and at most 150 KB, so the shelf, the page, the small cover and
the preview of a shared link take it as they take a cover today. It is stored with its values in `showcase_looks`.
The maker's picture stays in `showcase_entries` as the gateway made it when it was sent.

`internal/preview/letters.go` holds the letters already: `largest` sizes a title to its room in at most four lines
and `ramp` colours it from top to bottom in grains, with a dark edge and depth. A trial with that code on 28 December
set titles on three pictures, the one now live and a Russian title among them, and they read well at 240 pixels.

### The values

| Value | Automatic | What Sev may choose |
|---|---|---|
| Lettering | Of five, the one whose colours differ most (CIELAB) from the picture behind the title | Moonlight, Sunset, Steel, Gold, Leaf, None |
| Where the title stands | The calmer of the top and the foot, by the change in brightness from dot to dot | Top or foot |
| Colour of the side and lid | The picture's own colour, found as below | Four from the picture, or any of the 48 |
| Crop | The whole picture | Closer, up to 160 %, and where |

- **The colour** comes the way Android's Palette library does it. Median cut brings the picture to 16 colours. Each
  gets a score by its saturation, its lightness against 0.26, and its share of the picture, with the library's
  weights of 0.24, 0.52 and 0.24. The "dark vibrant" target comes first and "dark muted" second.
- **The colour then snaps** to the nearest of 48 sides, which grow from today's 12. Each has its ink, and a test
  holds each pair to a contrast of 4.5 to 1. Sides near the navy of the shop's wall are lighter, so that the box
  stands off it. The 48 are fixed rules in `showcase.css`, so a maker's box needs no style of its own, which the
  site's policy would refuse. The lid is the side with warm light on it, as now.
- **None** is Sev's press when the picture has its title in it. The gateway cannot tell: the live picture has "GRAND
  PRIX" and "BIOMETRICS" in it, and neither is its title.
- **A title that the pixel font lacks letters for**, such as a Chinese one, gets no lettering, and the desk says why.
  The font has Latin, Greek and Cyrillic letters.
- **What shows its cover whole** (ADR 0088), such as a book, a film or an artwork, starts with None.
- **The crop** works within the 720x960 that the maker saw and sent. At 160 % it keeps 450 pixels across, and the
  widest box on the shelf shows 320.

A new version starts with the lettering and place of the live one, and with the crop and colour too when its picture is
the same. An entry that was live before this change keeps its box as it is until Sev dresses it.

### Where the drawing happens

On the server, on the one press that covers and previews share (`coverDesk`), one at a time. While Sev chooses, the
desk asks for `/e/REVISION/box.png` with the values in the address, and the gateway keeps those pictures in memory
as it keeps previews. At approval it draws once more from the values and stores the result.

The cover's address gains the look: `?v=REVISION.LOOK`, where LOOK is a hash of the values. A browser keeps a cover
for a year, so dressing a live box again needs a new address. The preview's version (`makerKey`) takes the look too.

Options left: drawing in the phone's browser, where fonts and colours differ and the server would have to trust a
picture; lettering laid over the picture with CSS, which a shared link's preview lacks; keeping the maker's whole picture
for a wider crop, which adds up to 200 MB to each night's copy.

## 5. In front

`showcase_features` holds a NAME, since when, until when, and whether it is the big box. It belongs to the entry, so a
new version keeps it. Taking the entry down ends it.

- **Put it in front** makes an entry the first of the makers' boxes on the landing page and on the Showcase, before
  those with the strip. The newest press stands first. Up to three entries stand in front at once.
- **It ends** after 14 days. Sev may pick 7, 30 or "Until I stop it". One press stops it sooner.
- **A premiere** opens with the same press, by a tick that is on from the start (ADR 0101). Its address outlives the time in
  front, and "End the premiere" ends it.
- **The big box** is a tick, off at first. The entry then takes the first and largest place on the landing page, and our
  own boxes move one place on. One entry has it at a time, and a new one takes it over. The cover's 720 pixels
  cover the 320 of that place at two pixels to one. The opening of the Showcase stays with the city, whose rooms
  are drawn for it.

**The rest.** The landing page has four places for makers. Those in front come first and the newest fill the others, so
one place or more is always for a newcomer. All live entries stand on the Showcase, 48 to a page. The button on the
landing page says how many more there are, "See the whole Showcase, 9 more boxes", from the gateway's own count.

## 6. The same powers in the terminal

New commands of `ct-gateway admin`, through `deploy/admin.sh`:

| Command | What it does |
|---|---|
| `showcase-dress REVISION\|NAME [--letters NAME] [--place top\|foot] [--side 1-48] [--closer 100-160] [--at X,Y]` | Dresses a version; without values it prints the ones that hold |
| `showcase-box REVISION > box.png` | The dressed cover |
| `showcase-feature NAME [--days N \| --until-stopped] [--big]` | Puts an entry in front |
| `showcase-unfeature NAME` | Stops it |
| `showcase-undo NAME` | Puts back what the last decision changed, for 30 minutes |
| `showcase-forget NAME` | Ends Undo and deletes what it kept |
| `desk-code LABEL` | A code for one new passkey |
| `desk-passkeys`, `desk-passkey-remove ID` | Lists them, or ends one with its sessions |
| `desk-close` | Ends all sessions |
| `desk-log [DAYS]` | Who decided what, and when |

The commands from ADR 0078 stay as they are. `showcase-approve` uses the look that stands, or the automatic one.
The desk and the commands call the same functions, so they cannot drift apart.

## 7. Setting it up

### What the coordinator runs, with Sev's yes

1. Merge and deploy. The desk is closed until a passkey exists, and mails wait in their folder.
2. `AWS_PROFILE=communitytokens deploy/aws/create-alerts.sh --dry-run`, read it, then run it without `--dry-run`.
3. Commit `deploy/aws/alert.env`, which now names the topic, and deploy again.

`create-alerts.sh` stands beside `create-backup.sh` and works as it does: it reads everything first, stops on
surprises, and is safe to run again.

| It reads | It makes |
|---|---|
| `sts:GetCallerIdentity` | The topic `communitytokens-steward` in `ca-central-1` (`sns:CreateTopic`, `sns:TagResource`) |
| `ec2:DescribeIamInstanceProfileAssociations`, `iam:GetRole`, `iam:ListRolePolicies` | The inline policy `send-alerts` on the server's present role (`iam:PutRolePolicy`) |
| `sns:GetTopicAttributes`, `sns:ListSubscriptionsByTopic` | One subscription by email (`sns:Subscribe`) |

An instance has one role, and the backup's is on it. So the alerts get a second policy there:

```json
{"Version": "2012-10-17", "Statement": [{"Effect": "Allow", "Action": "sns:Publish",
  "Resource": "arn:aws:sns:ca-central-1:ACCOUNT:communitytokens-steward"}]}
```

`create-backup.sh` stops today when the role holds any policy beside its own. It learns the name `send-alerts`, with a
test, or its next run would refuse.

The script asks for Sev's address at a prompt and hands it to the AWS CLI on standard input
(`--notification-endpoint file:///dev/stdin`). It prints "the address you typed" and never the address, and writes it to no
file. The address lives at AWS alone, and the server cannot read it. `--check` says whether the subscription is
confirmed.

### What Sev does, once

1. **At a terminal:** run `create-alerts.sh --confirm` and paste the address of the Confirm subscription link from
   AWS's mail, which stays unpressed. It works for 48 hours.
2. **At a terminal:** run `deploy/admin.sh desk-code "Sev's phone"`. The code goes from that screen to the phone, and
   stays out of chats.
3. **On the phone:** open `steward.communitytokens.org/register`, type the code, and say yes to the passkey.
4. **On the desk:** press "Send me a test mail". When it lands in spam, mark it as wanted.

From then on the phone is enough. Another device of the same Apple or Google account has the passkey already. On any
other computer the browser shows a code for the phone's camera.

## 8. Logs, storage and rollback

**The journal** gets the REVISION, what became of it, and the passkey's number: `showcase entry rev_…: live (desk
passkey 1)`. Sign-ins are logged by that number, and failed tries as a count each hour. Titles, addresses, names,
reasons, network addresses, codes, cookies and mail texts stay out.

| What | Where | How long |
|---|---|---|
| A mail that waits | `/var/lib/ct-alert/out` | Until it is sent, at most 3 days |
| A mail that AWS refused | `/var/lib/ct-alert/refused` | 7 days |
| When a version had its mail and reminder | `showcase_alerts` | With the entry's row |
| A version's look and its dressed cover | `showcase_looks` | While it waits, is live or can be undone |
| What a decision dropped | `showcase_undo` | 30 minutes |
| Who decided what | `desk_log`: time, REVISION, act, passkey | 400 days |
| A passkey: public key, label, times | `desk_passkeys` | Until it is removed |
| A session's hash | `desk_sessions` | 30 days after its last use |
| A registration code's hash | `desk_codes` | 10 minutes |

All tables are new, so `showcase_entries` stays as ADR 0088 leaves it. The database deletes with `secure_delete`. A
night's copy can catch an undo row, and copies live for up to 407 days, as ADR 0078 says of removed entries. Dressed
covers double the pictures of live entries: 500 of them at 150 KB are 75 MB more.

**After a rollback** the older gateway opens the database and leaves the new tables alone.

- Boxes show the maker's own picture and one of the 12 colours, in today's order. The looks and what is in front come back
  with the next deploy.
- The desk's address answers as a box that does not exist. The admin commands of ADR 0078 work.
- Mails stop, since the older gateway writes none. The rollback prints that and names `showcase-queue`. What came
  meanwhile gets its mail after the next deploy.
- The rollback empties `showcase_undo` and `desk_sessions` with `sqlite3`, since the older gateway would leave them.

`deploy.sh --status` gains two lines: the last mail and how many wait in the folder. The desk's first page shows the same.

## What this touches, for those who merge

New files hold most of it: `internal/gateway/desk*.go`, `internal/gateway/alerts.go`, `internal/passkey/`,
`internal/store/desk.go`, `internal/preview/cover.go`, `web/desk.*`, `deploy/ct-alert.*`,
`deploy/aws/create-alerts.sh`, `deploy/aws/alert.env`.

| Shared file | The change |
|---|---|
| `internal/gateway/api.go` | The host in `ServeHTTP` and in `tlsAsk` |
| `internal/gateway/entries.go`, `drawn.go`, `showcase_entry.go` | The look in the cover's address, its version and `makerEntry` |
| `internal/gateway/admin_entries.go` | The `check` lines as a function that the mail and the desk share |
| `internal/store/entries.go` | Undo's rows in the two transactions that drop pictures; those in front first |
| `web/home_page.go`, `showcase_page.go`, `drawn.go`, `showcase.css` | Those in front, the count on the button, 48 sides |
| `web/security.html` | What the desk keeps, and "within 30 minutes" |
| `deploy/remote.sh`, `deploy.sh`, `ct-gateway.service`, `Caddyfile`, `create-backup.sh` | The unit, its folder, its status, the second policy |

`ct-play-or-watch` changes most of the Go files in this list, so this work starts from main once that is merged. The
desk takes the words, verbs and strips of a category from its `web/kinds.go`.

## Order of work

1. The store, Undo and the admin commands.
2. The look: colours, letters, the stored cover, the preview.
3. The shelf: those in front, the count.
4. The passkey and the desk.
5. The mails, the unit and the AWS script.

Parts 1 to 3 are useful from the terminal alone. Part 5 can ship before part 4: its mail then names the admin
command in place of the link.

## Tests

- **Alerts:** a burst makes one mail; the ceiling holds against 100 entries; one reminder; a restart sends none twice;
  a maker's words with a link, a false button, direction marks or 100 lines leave our link the only one in the mail.
- **The unit:** `scripts/test/test_alert.sh` with a false SNS on loopback, after `test_backup.sh`: success, 5xx, 403, a lost
  answer, credentials in no argument and no log. `systemd-analyze verify` runs in the deploy.
- **The door:** Chrome's virtual authenticator (DevTools, WebAuthn) registers and signs in. A wrong origin, an old challenge, a
  used challenge, a POST from a box's host, a GET of every address and a request without a session change nothing.
- **Reach:** a test walks every route of the desk's host and checks that `/api/`, `/v1/`, `/mcp` and the site are absent.
- **Undo:** each decision and back gives the same rows, byte for byte; refused after the maker's change; gone after 30
  minutes.
- **Drawing:** all 48 pairs reach 4.5 to 1; titles of 1 to 60 letters in Latin, Greek, Cyrillic and Chinese; a picture of one
  colour; size and weight within the limits.
- **Pages:** 320 to 1920 pixels, 200 % zoom, keyboard, without a script, words of at least 15 pixels and buttons of 44.

## What was built another way

| This text | Built | Why |
|---|---|---|
| Undo refuses when the maker changed or removed the entry | The maker's next act on the entry ends Undo in the same transaction | What the decision dropped goes sooner, and Undo has one state to check |
| The band of dusk stands on each cover | It stands where the picture is busy, in the dark of the side's colour | On a calm or a white picture it made the box grey, and the letters have a dark edge of their own |
| The titles are lettered as in the previews | Each letter is two thirds of a dot wider | Thin letters fell behind the titles on our own boxes |
| Phone, Laptop and Its page show the box alone | The shelf has our own boxes beside it | It shows whether the box holds its place |
| A session lasts 12 hours | 30 days after its last use | Sev, 28 December 2026: "the approval should be simple" |
| Buttons and words of 15 pixels and more | Words of 16 pixels and more | The check of the Showcase's pages asks for 16 |
| A press asks for `Sec-Fetch-Site` beside `CrossOriginProtection` | A browser that sends no such header is refused | The desk sends no Referer, so a form's `Origin` is `null` and decides nothing |
| Five wrong codes end a code | Wrong codes count for nothing, and a code has eight letters | Anybody could end the steward's code at will. Eight letters keep guessing hopeless |
| `showcase_features` is deleted when the entry is taken down | A place in front ends whenever the entry has no live version: after an Undo of its approval too, and at the first look after a rollback in which it was taken down | It would hold one of the three places, and a later approval would take it over |
| Without a session each address shows the same door | A press leads to the page that it came from, and the door stands there | The browser loads the page again after the passkey, and would otherwise send the press a second time |
| Undo takes back the last decision on an entry | It takes back the one that the page showed, and says so when another came since | Two devices may be open at once |
| The unit runs as `ct`, with the database out of its sight | It runs as `ct-alert`, and shares the folder with `ct` through a group | A process of `ct` could reach the database through `/proc/PID/root` of the gateway |
| Sev presses Confirm in the mail from AWS | Sev pastes that link into `create-alerts.sh --confirm`, which sets `AuthenticateOnUnsubscribe` | The link at the foot of each mail would end the mails for a thief of one, or for a scanner that opens links |
| An answer of AWS beside 200, 429 and 5xx sets the mail aside | Only `InvalidParameter` does. For a missing right, topic or signature the mail stays and the unit fails | Such an answer says nothing about the mail, which the next minutes could send |
| The page of a version begins with the box, and that of a live entry too | The checks, and a word that the version is newer, stand above the box. After an approval Undo and the place in front come first | Approve is in sight from the start, and the checks were not |
| An artwork alone starts with None | So do a book, a blog, music and a film | Their covers show whole and nearly always have the title in them. A box of a game or an app keeps our letters |
| The title's room is 624 pixels wide, 40 from the end | It is 600 wide and 48 from the end | The fronts have several shapes, and the cover fills each. The narrowest one cuts 6% from each side, and the strip cuts 3% from the top and the foot |
| All three answers stand in the bar on a phone | "Open the game" and Approve do. Decline and Ask for a change stand below the box | Sev: "the approval should be simple" |
| The desk says "Open the game" | It says "Play the game", "Read the book" or "Look at the artwork" | Each category has its verb in `web/kinds.go` |
| "I saw it call community computers" | For a finished work it says "I saw the calls of its maker's key in the ledger" | A book makes no calls. `showcase-queue` has the label of the key, which is out of the desk's reach |
| The button counts "9 more boxes" | "9 more creations" | Books and pictures in frames stand there too |
| The gateway deletes nothing in the mail folder | It deletes a mail that waited three days, and a refused one after seven, each hour | The unit starts for a mail alone |

## What only Sev can answer

| Question | Assumed meanwhile |
|---|---|
| Which address gets the mails? | The one where Sev reads reports today. It is typed at the prompt, and a second one can be added |
| Does the title go on the cover unless Sev says None? | Yes on the box of a game or an app, so that Approve alone gives a full box. A book or a film starts with None |
| May a maker's box take the big place of Vancouver Pixels? | Yes, as a tick that is off at first |
| May a declined picture stay for 30 minutes, for Undo? | Yes, with "Forget it now" for one that should go |
| Does anyone else decide, April for one? | Sev alone. Another person would get a passkey of their own |
| Is one reminder after a day right? | Yes |
| Should makers read that we may set their title on the cover? | Yes. The form says so at the picture to whoever sends a box, and an author reads no such line |
