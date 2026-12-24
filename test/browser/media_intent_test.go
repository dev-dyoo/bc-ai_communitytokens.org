package browser

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// intentCase is one message and the route it should take: "sure image: <prompt>" or "sure video:
// <prompt>" skips the chat box; "after" goes to the chat model with the history, and the page makes
// the image after its answer; "words" goes to the chat model, whose answer in words stays; "chat" is
// no request for an image at all.
type intentCase struct{ say, want string }

// intentAnywhere holds in a new conversation and in one with turns.
var intentAnywhere = []intentCase{
	// Plain requests.
	{"Draw me a cat", "sure image: cat"},
	{"draw a cat that is not black", "sure image: cat that is not black"},
	{"Make a picture of a cat on a bike", "sure image: a cat on a bike"},
	{"Hello, can you create an image of a cedar forest?", "sure image: a cedar forest"},
	{"Hey, um, could you please make me an image of a red fox. Thank you.", "sure image: a red fox"},
	{"Could you just draw a sailboat?", "sure image: sailboat"},
	{"I'd like a picture of a sailboat please", "sure image: a sailboat"},
	{"Create an image of a dog. It should wear a hat.", "sure image: a dog. It should wear a hat"},
	{"create image:a red kite", "sure image: a red kite"},
	{"Paint me a watercolour painting of a heron", "sure image: watercolour painting of a heron"},
	// Review finding Q3: plain requests that were missed.
	{"Can I get a picture of a red barn?", "sure image: a red barn"},
	{"Can I have an image of a red barn", "sure image: a red barn"},
	{"I want to see a picture of a red barn", "sure image: a red barn"},
	{"I'd like to see a picture of a red barn", "sure image: a red barn"},
	{"I would like to see a picture of a red barn", "sure image: a red barn"},
	{"Make me a really cute picture of a kitten", "sure image: really cute picture of a kitten"},
	{"Create a high quality image of a tiger", "sure image: high quality image of a tiger"},
	{"Generate two images of a tiger", "sure image: a tiger"},
	{"Make me a five second video of a dog running", "sure video: five second video of a dog running"},
	{"Picture of a red barn please", "sure image: a red barn"},
	{"Would you mind drawing me a cat", "sure image: cat"},
	{"draw a cat but don't make it scary", "sure image: cat but don't make it scary"},
	{"draw a cat, do not make the background dark", "sure image: cat, do not make the background dark"},
	{"draw a sign that says stop making excuses", "sure image: sign that says stop making excuses"},
	// More plain requests.
	{"Could we have a photo of a tram in the snow?", "sure image: a tram in the snow"},
	{"I want a picture of a fox in the woods", "sure image: a fox in the woods"},
	{"Show me a picture of a sunset", "sure image: a sunset"},
	{"Give me a picture of a penguin", "sure image: a penguin"},
	{"Good morning! Please draw me a robin.", "sure image: robin"},
	{"Is it possible to make a picture of a whale?", "sure image: a whale"},
	{"Would you be able to create an image of a canoe?", "sure image: a canoe"},
	{"I was wondering if you could draw a moose", "sure image: moose"},
	{"Draw a man taking photos", "sure image: man taking photos"},
	{"Draw a woman painting a fence", "sure image: woman painting a fence"},
	{"Draw a cat holding a photo of a dog", "sure image: cat holding a photo of a dog"},
	{"Draw a cat chasing its tail", "sure image: cat chasing its tail"},
	{"Draw an old man and his dog", "sure image: old man and his dog"},
	{"Draw a knight with a python", "sure image: knight with a python"},
	{"Draw a lamp next to a chair", "sure image: lamp next to a chair"},
	{"Draw three cats", "sure image: three cats"},
	{"A picture of a red canoe, please", "sure image: a red canoe"},
	{"Make a photorealistic portrait of a king", "sure image: photorealistic portrait of a king"},
	{"Do me a favour and draw a duck", "sure image: duck"},
	{"paint a sunset", "sure image: sunset"},
	{"Draw a man who will win a race", "sure image: man who will win a race"},
	{"Draw a robot reading a letter", "sure image: robot reading a letter"},
	{"Draw a wall of flowers", "sure image: wall of flowers"},
	{"Hi there! Draw a cat", "sure image: cat"},
	{"hello there can you draw me a snowman", "sure image: snowman"},
	{"Paint a picture of a snowy owl", "sure image: a snowy owl"},
	{"draw a birthday card with balloons", "sure image: birthday card with balloons"},
	{"can you make an image for me of a waterfall", "sure image: a waterfall"},
	{"hey could you whip up a picture of a sleepy sloth", "sure image: a sleepy sloth"},
	{"alright let's have a picture of a cactus wearing sunglasses", "sure image: a cactus wearing sunglasses"},

	// Q1: requests that lean on the conversation, or on an earlier sentence.
	{"Draw the dragon from your story", "after"},
	{"Rex is a three-legged blue dog with one ear. Draw a picture of Rex.", "after"},
	{"Draw the first one", "after"},
	{"Draw the second one instead", "after"},
	{"Draw the main character", "after"},
	{"Draw the cat again but blue", "after"},
	{"Now draw the dog too", "after"},
	{"Make a picture of the last scene", "after"},
	{"Draw a picture of his house", "after"},
	{"Design a logo for it", "after"},
	{"Make a poster about this", "after"},
	{"Draw a picture of the second option", "after"},
	{"Tell me about the harbour. Then draw a picture of a boat.", "words"},
	{"Translate to French. Can you draw me a cat?", "words"},
	{"Make a picture of that", "after"},
	{"Draw it again", "after"},
	{"Create an image of the story you wrote", "after"},
	{"Draw the cat you just described", "after"},
	{"I don’t have a photo yet. Make an image of a lighthouse.", "after"},
	{"Our bakery is called Sunrise, make a logo for our bakery", "after"},
	{"Make another picture of a cat", "after"},
	{"Draw a cat like that", "after"},
	{"Draw a cat like the one you mentioned", "after"},
	{"Make a picture of a boy from the story", "after"},
	{"Draw their house", "after"},
	{"Make a better picture of a cat", "after"},
	{"Draw a picture of my dog", "after"},
	{"Design a logo for my bakery", "after"},
	{"Draw a picture of you", "after"},
	{"Also draw a horse", "after"},
	{"Make a video of what happens next", "after"},
	{"Draw me something nice", "after"},
	{"Make an image of these three animals", "after"},

	// Second review: more words that point back.
	{"Draw a more detailed version", "after"},
	{"draw a version with a hat", "after"},
	{"make a more detailed picture", "after"},
	{"create an image with more trees", "after"},
	{"draw a cat as described", "after"},
	{"draw a house like before", "after"},
	{"draw a picture of both dogs", "after"},
	{"draw a picture of all the animals", "after"},
	{"draw a close-up of a cat", "after"},
	{"Draw a picture of my cat", "after"},
	{"Draw a cat. The cat sleeps on a red mat.", "after"},
	{"Draw a bridge between two hills", "after"},

	// Q2: wordings that mean text or a choice. An answer in words stays.
	{"draw the line at swearing", "words"},
	{"draw a contract for a plumber", "words"},
	{"draw a bill of sale for a car", "words"},
	{"sketch a business model for a cafe", "words"},
	{"draw a hand of poker", "words"},
	{"draw inspiration from nature", "words"},
	{"draw customers to a shop", "words"},
	{"Can you help me draw a cat", "words"},
	{"write code to draw a circle", "words"},
	{"draw a name from this list: Ann, Bob, Cy", "words"},
	{"draw a number between 1 and 10", "words"},
	{"draw a winner from these names: Ann, Bob", "words"},
	{"draw a card from the deck", "words"},
	{"draw a tarot card for me", "words"},
	{"draw me a schedule for the week", "words"},
	{"draw me a list of groceries", "words"},
	{"draw a budget for a trip to Rome", "words"},
	{"draw a letter to my landlord", "words"},
	{"draw a will for my father", "words"},
	{"sketch an essay about freedom", "words"},
	{"sketch the plot of Hamlet", "words"},
	{"sketch a solution to this problem", "words"},
	{"draw me a line of code that prints hello", "words"},
	{"draw a connection between these two events", "words"},
	{"draw the moral from this story", "words"},
	{"draw a triangle and calculate its area", "words"},
	{"draw me a cat using text characters", "words"},
	{"create an image of my disk", "words"},
	{"draw a random ticket", "words"},
	{"sketch a proof of the theorem", "words"},
	{"draw me a meal plan", "words"},
	{"sketch a short story about a lighthouse", "words"},
	{"draw a flowchart of the login steps", "words"},
	{"draw a table of prices", "words"},
	{"create a Docker image of a web server", "words"},
	{"make a training video", "after"},
	{"draw a cat or a dog", "after"},
	{"draw a square, then tell me its area", "words"},
	{"make a picture of a cat and send it to Ann", "words"},
	{"Draw a cat in ASCII", "words"},
	{"draw a circle in python", "words"},
	{"My teacher asked me to draw a cat for class", "words"},
	{"Make a picture of a cat and write a poem about it", "words"},
	{"Can you paint a room in one day?", "words"},
	{"Draw a cat. Never mind, don't draw anything.", "words"},
	{"Show me a video of a lion", "after"},
	{"I like a picture of a cat", "words"},
	{"Give me a picture of a typical customer", "after"},

	// No request for an image.
	{"What is in this picture?", "chat"},
	{"Who painted this picture of a lady?", "chat"},
	{"Did you draw a picture of a cat?", "chat"},
	{"How do I draw a cat?", "chat"},
	{"Don't draw a cat", "chat"},
	{"Please don’t make a picture of my house", "chat"},
	{"Can you not draw a cat?", "chat"},
	{"Never create an image of a person", "chat"},
	{"Draw a conclusion from these numbers", "chat"},
	{"Can you draw some useful conclusions about the survey?", "chat"},
	{"Draw a comparison between Go and Rust", "chat"},
	{"Draw on your knowledge of history", "chat"},
	{"Draw up a contract for a tenant", "chat"},
	{"Sketch out a plan for the week", "chat"},
	{"Paint a picture of the economy", "chat"},
	{"Can you paint a picture of how the market works?", "chat"},
	{"Give me a clear picture of the situation", "chat"},
	{"Show me a picture frame store", "chat"},
	{"Make a logo recommendation", "chat"},
	{"Create an image gallery in HTML", "chat"},
	{"Illustrate the difference between TCP and UDP", "chat"},
	{"Give me a video recommendation", "chat"},
	{"Draw a picture, please", "chat"},
	{"Tell me about Vancouver", "chat"},
	{"/image a cat", "chat"},
	{"Make a description of a picture of a cat", "chat"},
	{"Make a caption for a photo of a dog", "chat"},
	{"I need a graphics card recommendation", "chat"},
	{"Which model can make a picture of a cat?", "chat"},
	{"Why did you draw a cat?", "chat"},
	{"Make a paper clip chain", "chat"},
	{"Design a logo", "chat"},
	{"Can I have a photo?", "chat"},
	{"Give me some advice about photo editing", "chat"},
	{"Make the picture brighter", "chat"},
}

// intentFirst holds for the first message of a conversation. In one with turns each of these goes to
// chat first, since "the", a name or a subject with no article can point back at what was said.
var intentFirst = []intentCase{
	{"Make a picture of Paris at night", "sure image: Paris at night"},
	{"create image: neon skyline", "sure image: neon skyline"},
	{"Create a short video of waves in Vancouver", "sure video: waves in Vancouver"},
	{"hey can you make me a video of waves crashing", "sure video: waves crashing"},
	{"Make me a cat picture", "sure image: cat picture"},
	{"Make a cat video", "sure video: cat video"},
	{"Make pictures of birds", "sure image: birds"},
	{"Can you generate some pictures of mountains?", "sure image: mountains"},
	{"Design a coffee shop logo", "sure image: coffee shop logo"},
	{"Draw dogs playing poker", "sure image: dogs playing poker"},
	{"draw cats", "sure image: cats"},
	{"Draw water lilies", "sure image: water lilies"},
	{"Draw Batman", "sure image: Batman"},
	{"draw me puppies", "sure image: puppies"},
	{"draw a picture of rex", "sure image: rex"},
	{"make a video of rex running", "sure video: rex running"},
	{"sketch mountains at dawn", "sure image: mountains at dawn"},
	{"Draw the moon", "sure image: the moon"},
	{"Create an image of the Eiffel Tower", "sure image: the Eiffel Tower"},
	{"Draw a castle with the moon above", "sure image: castle with the moon above"},
}

// TestChatMediaIntentPhrases runs the page's own detectDirectMediaIntent on each message.
func TestChatMediaIntentPhrases(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	js, err := os.ReadFile("../../web/chat/messenger.js")
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?s)\n    function detectDirectMediaIntent\([^)]*\) \{\n.*?\n    \}\n`).Find(js)
	if fn == nil {
		t.Fatal("messenger.js has no detectDirectMediaIntent")
	}
	p := newChatTab(t, chatViewport{name: "phrases", width: 800, height: 600, scale: 1})
	check := func(say, want string, talked bool) {
		t.Helper()
		got := p.eval(say, `(() => {`+string(fn)+`
			const r = detectDirectMediaIntent(`+jsString(say)+`, `+strconv.FormatBool(talked)+`);
			return !r ? "chat" : r.sure ? "sure " + r.kind + ": " + r.prompt : r.words ? "words" : "after"; })()`)
		if got != want {
			t.Errorf("%q (talked %v): %q, want %q", say, talked, got, want)
		}
	}
	for _, c := range intentAnywhere {
		check(c.say, c.want, false)
		check(c.say, c.want, true)
	}
	for _, c := range intentFirst {
		check(c.say, c.want, false)
		check(c.say, "after", true)
	}
}
