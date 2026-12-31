# Build a web app on Community Tokens

A web app on any site can use the computers that people share on this network.
The app needs no server of its own: the browser calls the gateway, and the gateway
picks a computer for each call.

## Call the pool

The address is `https://gateway.communitytokens.org/v1`, in the shape of the
OpenAI API. Send `model: "auto"`, and the gateway picks the computer and the
model.

```js
const answer = await fetch("https://gateway.communitytokens.org/v1/chat/completions", {
  method: "POST",
  headers: { Authorization: `Bearer ${key}`, "Content-Type": "application/json" },
  body: JSON.stringify({ model: "auto", messages: [{ role: "user", content: "Write a haiku about the tide." }] }),
});
if (!answer.ok) {
  const failed = await answer.json().catch(() => null); // a computer's own error can have any shape
  throw new Error(failed?.error?.message ?? `The gateway answered ${answer.status}`);
}
const poem = (await answer.json()).choices[0].message.content;
const box = answer.headers.get("X-CT-Box");
```

| Work | Call |
|---|---|
| Text | `POST /v1/chat/completions`, with `"stream": true` for an answer in pieces |
| Pictures | `POST /v1/images/generations`, with `"response_format": "b64_json"` |
| Speech | `POST /v1/audio/speech` |
| Transcription | `POST /v1/audio/transcriptions`, as a form with the file |
| Video | `POST /v1/videos`. Some computers answer with a job: ask `GET /v1/videos/{id}` until it is done, then fetch `GET /v1/videos/{id}/content` with the same key and show it from a blob URL. Ask every 2 seconds or slower, and ask again after a 429, a 502, a 503, a 504 or a lost connection: the job runs on. Ask for the file again after a 429, a 503 or a lost connection alone: a 502 or a 504 says that the computer could not give it. A key has 60 downloads a minute and 1,000 a day |
| What is online now | `GET /v1/models` |

## Keys

Ask each person for their own key. They get one at
[communitytokens.org](https://communitytokens.org) under **Get an API key**. A web
app cannot make a key for them: that page shows what they agree to.

Leave your own key out of the page. Everyone who opens a page can read what is in
it.

How many calls a key may make in a minute and in a day differs from one gateway to the next, and can change. Each
one says its own at `/api/site`, as `rate_per_minute` and `rate_per_day`:

```sh
curl https://communitytokens.org/api/site
```

## Tell people who can read what they send

The gateway handles each prompt and stores no prompt or answer text. The prompt
goes to a volunteer's computer, and to another one when the first fails or is
busy. The owner of each can read it, and `X-CT-Box` names only the one that
answered. Say so where people choose this source, and let them choose it: a
private note on a board should go to a stranger's computer only when its author
decides that.

## Credit the computer

Each answer names the computer that did the work in `X-CT-Box` and the model in
`X-CT-Model`. Show it, for example as "Painted by warden", and link to
`https://communitytokens.org/hero/<box>`. The credit is what the people who share
their computers get for it.

## Volunteers' computers have limits

Computers come and go, and a picture can take a minute. Ask for a few things at a
time.

- **429 with the message `rate limit`:** the key has used its calls for this minute
  or for the last 24 hours. Tell the person.
- **Any other 429, a 409 or a 503:** the suitable computers are busy or away. Ask
  again after a wait that grows each time, or after `Retry-After` when the answer
  has one.

An app's users can help it grow. Someone with a strong computer can
[share it](https://communitytokens.org/#share-your-computer), and it then serves
everyone on the network.
