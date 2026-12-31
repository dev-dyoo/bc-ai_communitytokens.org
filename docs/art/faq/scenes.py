"""The pictures of the FAQ, one for each question. scene(name) gives its frames; the first one says it all, for
whoever takes no motion. What matters stands between x 14 and x 146: a card may cut the rest."""
from kit import *

SCENES = {}


def scene(name, frames, slow=1.0):
    def take(fn):
        SCENES[name] = (fn, frames, slow)
        return fn
    return take


def phone(s, x, y, lines=True):
    s.soft(x, y, 26, 46, '#2c2f55', INK, '#6d74c9')
    s.r(x + 3, y + 5, 20, 32, '#0b1a70')
    s.r(x + 10, y + 2, 6, 1, GREYD)
    s.soft(x + 10, y + 39, 6, 4, GREYL)
    if lines:
        s.r(x + 5, y + 8, 12, 5, WHITE)
        s.r(x + 6, y + 10, 8, 1, NAVY)
        s.r(x + 9, y + 16, 12, 7, LIME)
        s.r(x + 11, y + 18, 8, 1, LIMED)
        s.r(x + 11, y + 20, 6, 1, LIMED)
        s.box(x + 5, y + 29, 16, 6, WHITE, GREYD)


def house(s, x, y, w=50, wall='#6b3140', roof='#2b2350', lit=True):
    """a house whose floor stands at y, with one big window"""
    top = y - 36
    s.poly([(x - 5, top), (x + w // 2, top - 20), (x + w + 4, top)], roof, INK)
    s.r(x + w - 13, top - 17, 6, 12, '#4a2431')
    s.r(x + w - 14, top - 19, 8, 2, INK)
    s.poly([(x - 5, top), (x + w // 2, top - 20), (x + w + 4, top)], roof, INK)
    for i in range(4, 20, 4):
        s.l(x + w // 2 - i, top - 20 + i, x + w // 2 + i, top - 20 + i, '#3d3270')
    s.box(x, top, w, 36, wall, INK)
    for j in range(top + 4, y - 1, 5):
        s.r(x + 1, j, w - 2, 1, '#52232f')
    s.box(x + 7, top + 5, w - 14, 27, AMBER if lit else '#1c2147', INK)
    if lit:
        s.glow(x + w // 2, top + 8, 22, 26, GOLD, 1.3, (x + 8, top + 6, x + w - 8, top + 31))
        s.r(x + 8, top + 27, w - 16, 4, WOOD)
    s.r(x + 5, top + 32, w - 10, 2, '#8f94b8')


@scene('what', 8)
def what(t):
    s = Scene()
    s.night(74, 11)
    house(s, 94, 78)
    s.glow(119, 60, 44, 30, '#5a3f5c', .5, (0, 74, W, H))
    s.computer(108, 71, 'laugh' if t in (4, 5) else 'smile')
    s.wire([(38, 82), (90, 82)])
    s.wire([(90, 82), (90, 70)])
    s.wire([(90, 70), (99, 70)])
    # the gateway stands on a post in the middle
    s.box(69, 58, 4, 24, '#54577a', INK)
    s.soft(58, 38, 26, 21, BEIGE, INK, BEIGEL, BEIGED)
    s.box(61, 41, 20, 13, '#1c4fd8')
    s.disc(71, 47, 5, LIME, LIMED)
    s.p('#1c4fd8', (71, 45), (70, 48), (72, 48), (71, 47))
    s.art(['..ggggg..', '.g.....g.', 'g..ggg..g', '..g...g..'], {'g': LIME}, 67, 31)
    phone(s, 15, 34)
    # a question goes out white, and its answer comes back lime
    path = [(44, 60), (56, 66), (70, 66), (84, 60), (84, 42), (70, 16), (52, 24), (42, 44)]
    x, y = path[t]
    if t < 4:
        s.bubble(x, y, 15, 12, WHITE, 'left')
        s.art(['.bb.', 'b..b', '..b.', '....', '..b.'], {'b': NAVY}, x + 6, y + 3)
    else:
        s.bubble(x, y, 17, 12, LIME, 'right')
        s.r(x + 3, y + 3, 11, 1, '#0d3a06')
        s.r(x + 3, y + 5, 9, 1, '#0d3a06')
        s.r(x + 3, y + 7, 10, 1, '#0d3a06')
    return s


@scene('free', 8)
def free(t):
    s = Scene()
    s.room('#6b2d3e', '#a8474a', '#d8745a', 70, 'stripe', 66)
    s.lampshade(66)
    s.cast('showcase/cast-bear', 20, 68, t)
    # the till shows 0
    s.box(58, 22, 40, 20, '#02031a', INK, '#1d2472')
    s.r(56, 20, 44, 3, GREYL)
    s.r(56, 42, 44, 2, GREYDD)
    s.disc(78, 32, 7, LIME)
    s.disc(78, 32, 4, '#02031a')
    s.r(73, 29, 11, 7, LIME)
    s.r(76, 28, 5, 9, '#02031a')
    s.r(74, 44, 8, 3, GREYDD)
    s.box(52, 46, 52, 20, GREY, INK, WHITE, GREYD)
    for j in range(3):
        for i in range(5):
            s.box(56 + i * 7, 49 + j * 5, 6, 4, PAPER if i < 4 else LIME, GREYD)
    s.box(93, 50, 8, 12, '#a0a0a0', GREYD)
    # a jar for gifts
    s.box(114, 42, 24, 25, '#a9d6e8', INK, WHITE)
    s.r(116, 44, 20, 21, '#cdeaf4')
    s.box(112, 38, 28, 5, '#8fbfd4', INK, WHITE)
    for x, y in ((116, 57), (125, 56), (120, 50), (128, 49)):
        s.heart(x, y, RED, PINK, REDD)
    fall = [-9, 14, 20, 26, 32, 40, -9, -9][t]
    s.heart(122, fall, RED, PINK, REDD) if 0 < fall < 38 else None
    s.r(0, 66, W, 24, WOOD)
    s.r(0, 66, W, 4, WOODL)
    s.r(0, 66, W, 1, GOLD)
    s.r(0, 70, W, 1, WOODDD)
    for x in range(-14, W, 48):
        s.box(x + 4, 75, 40, 20, WOOD, WOODDD, None, None)
        s.r(x + 6, 77, 36, 1, WOODL)
    return s


@scene('start', 4, .7)
def start(t):
    s = Scene()
    s.night(80, 21)
    s.r(20, 11, 124, 68, '#05061a')
    s.box(18, 9, 124, 68, GREY, INK, WHITE, GREYD)
    s.fade(20, 11, 120, 10, NAVY, '#1084d0', True)
    s.bubble(23, 13, 8, 5, WHITE, None)
    s.r(34, 15, 34, 2, WHITE)
    for i in range(3):
        s.box(108 + i * 10, 12, 9, 8, GREY, INK, WHITE)
    s.r(110, 17, 4, 1, INK)
    s.box(120, 14, 5, 4, GREY, INK)
    s.l(131, 14, 134, 17, INK)
    s.l(134, 14, 131, 17, INK)
    s.box(22, 23, 116, 26, WHITE, GREYD)
    s.computer(27, 47, 'smile', w=24)
    s.bubble(56, 27, 74, 14, '#d9ffd0', 'left')
    s.text(93 - s.wide('Hello! Ask me') // 2, 30, 'Hello! Ask me', '#0d3a06')
    press = t == 1
    o = 1 if press else 0
    s.box(34, 53, 92, 20, LIME, INK, None if press else LIMEL, None if press else LIMED)
    if press:
        s.r(35, 54, 90, 1, LIMED)
        s.r(35, 54, 1, 18, LIMED)
    s.text(39 + o, 59 + o, 'Start chatting', '#062b00')
    s.cursor(106, 62 if press else (66 if t in (0, 2) else 69))
    return s


@scene('private', 8)
def private(t):
    s = Scene()
    s.room('#123a4a', '#1f6a70', '#4aa08a', 72, 'diamond', 80)
    # its reader looks over the edge
    s.cast('showcase/cast-frog', 53, 52, (3, 3, 3, 4, 4, 3, 0, 3)[t])
    s.r(14, 37, 1, 1, INK)
    s.r(16, 38, 132, 50, '#0c2a36')
    s.box(14, 36, 132, 50, PAPER, INK)
    s.r(15, 84, 130, 1, BEIGED)
    s.r(92, 41, 1, 40, BEIGED)
    s.text(20, 42, 'Dear AI,', NAVY)
    for y, w in ((57, 62), (63, 54), (69, 65), (75, 38)):
        x = 20
        n = y
        while x < 20 + w:
            n = (n * 7 + 5) % 11
            k = min(4 + n, 20 + w - x)
            s.r(x, y, k, 1, '#30408f')
            for i in range(0, k, 3):
                s.p('#30408f', (x + i, y - 1), (x + i + 1, y + 1))
            x += k + 3
    s.box(120, 41, 20, 19, '#d9f0ff', INK)
    s.heart(125, 46, RED, PINK, REDD)
    for i in range(3):
        s.l(100, 45 + i * 4, 116, 47 + i * 4, '#7b7fae')
    for y, w in ((67, 44), (73, 40), (79, 28)):
        s.r(98, y, w, 1, '#30408f')
    # fingers on the card
    for x in (58, 63, 68, 95, 100, 105):
        s.soft(x, 34, 5, 7, '#4fbf45', INK)
    return s


@scene('coin', 4, .8)
def coin(t):
    s = Scene()
    s.room('#2b1c5a', '#4a3390', '#7d5cc8', 74, 'diamond', 80)
    s.shelf(76, h=14)
    straw = ['......gg........', '...g.gggg.g.....', '..ggggGGgggg....', '...oggggggo.....', '..oRRgggRRRo....', '.oRhRRRRyRRRo...', '.oRRRyRRRRRRo...', '.oRyRRRRyRRRo...',
             '.oRRRRyRRRyRo...', '..oRRRRRRRRo....', '..oRRyRRyRRo....', '...oRRRRRRo.....', '....oRRyRo......', '.....oRRo.......', '......oo........']
    s.art(straw, {'g': '#3fbf3a', 'G': LIMED, 'o': REDD, 'R': RED, 'h': PINK, 'y': GOLD}, 22, 8)
    s.text(44, 12, 'strawberry', WHITE, '#1a0f3d')
    # three tiles, and the scissors that cut them
    x = 14
    for word, w, c in (('str', 28, '#ffd9e0'), ('aw', 24, '#d9ffd0'), ('berry', 38, '#d9f0ff')):
        s.r(x + 2, 42, w, 24, '#1a0f3d')
        s.box(x, 40, w, 24, c, INK, WHITE)
        s.r(x + 1, 61, w - 2, 2, '#b0a8c8')
        s.text(x + (w - s.wide(word)) // 2 + (1 if word == 'str' else 0), 47, word, INK)
        x += w + 5
    op = t in (0, 2)
    for cx in (44, 73):
        a, b = (5, 8) if op else (3, 6)
        for w, c in ((3, INK), (1, WHITE)):
            s.l(cx - a, 27, cx + 2, 39, c, w)
            s.l(cx + a, 27, cx - 2, 39, c, w)
        for x in (cx - a - 1, cx + a + 1):
            s.disc(x, 25, 3, AMBER, INK)
            s.r(x - 1, 24, 3, 3, '#4a3390')
    s.r(116, 49, 4, 2, WHITE)
    s.r(116, 53, 4, 2, WHITE)
    s.box(123, 38, 23, 28, '#02031a', INK, '#1d2472')
    s.text(130, 45, '3', LIME, None, 2)
    return s


@scene('can-mine', 8)
def can_mine(t):
    s = Scene()
    # a photographer's red curtain
    s.r(0, 0, W, 70, '#8c1a33')
    for x in range(-2, W, 10):
        s.r(x, 0, 3, 70, '#6b1229')
        s.r(x + 6, 0, 2, 70, '#b02a45')
    s.r(0, 0, W, 5, '#5a0f22')
    s.r(0, 70, W, 20, '#8a4f26')
    s.r(0, 70, W, 1, WOODDD)
    s.r(0, 77, W, 1, '#6b3a1b')
    s.r(0, 84, W, 1, '#6b3a1b')
    s.glow(80, 24, 90, 44, '#e0506a', .55, (0, 5, W, 70))
    # the back row stands on a bench
    s.box(12, 45, 136, 6, WOODL, INK, GOLD)
    s.r(20, 51, 4, 22, WOODD)
    s.r(136, 51, 4, 22, WOODD)
    face = lambda i: 'blink' if t == (i * 2 + 1) else 'smile'
    s.computer(20, 45, face(0), 'pc')
    s.computer(66, 45, face(1), 'mac', body='#c9ced9')
    s.computer(102, 45, face(2), 'game', body='#c9ced9')
    s.computer(14, 80, face(3), 'station', body='#c9ced9')
    s.computer(106, 80, face(0), 'pc')
    # one place is free
    for x in range(60, 103, 4):
        s.r(x, 54, 2, 1, WHITE)
        s.r(x, 80, 2, 1, WHITE)
    for y in range(54, 80, 4):
        s.r(60, y, 1, 2, WHITE)
        s.r(102, y, 1, 2, WHITE)
    s.text(63 + (38 - s.wide('Yours?')) // 2, 64, 'Yours?', GOLD if t % 4 < 3 else WHITE, '#4a0b1c')
    return s


@scene('do', 8)
def do(t):
    s = Scene()
    s.panels()
    s.glow(80, 24, 90, 40, '#1c3fb0', .6)
    for x in (30, 64, 96, 128):
        s.glow(x, 0, 16, 44, '#4a6fe0', .45)
    s.shelf(49, h=7)
    s.r(0, 56, W, 4, '#060d44')
    s.r(0, 80, W, 10, '#453a63')
    s.r(0, 80, W, 1, '#7d6d9c')
    # talk
    s.bubble(14, 14, 34, 28, WHITE, 'left')
    for i in range(3):
        s.disc(23 + i * 8, 28 - (1 if t % 4 == i else 0), 2, NAVY)
    # a picture
    s.box(54, 11, 28, 38, WOODL, INK, GOLD, WOOD)
    s.box(58, 15, 20, 30, SKY, INK)
    s.disc(72, 22, 3, GOLD)
    s.poly([(59, 43), (59, 36), (65, 28), (71, 37), (76, 32), (76, 43)], '#3f8f4a')
    s.r(59, 41, 18, 3, '#2d6b38')
    # a film
    s.box(87, 19, 24, 30, '#1a1b30', INK)
    for y in range(21, 48, 5):
        s.r(89, y, 2, 3, WHITE)
        s.r(107, y, 2, 3, WHITE)
    for j in range(3):
        s.r(93, 21 + j * 9, 12, 8, ('#ff9bb0', '#ffb84a', '#9be08a')[(j + t) % 3])
        s.r(97 + (j + t) % 3, 24 + j * 9, 3, 4, INK)
    # a game
    s.box(117, 9, 28, 40, '#8b2fc9', INK, '#d48bff', '#4d1575')
    s.r(118, 43, 26, 3, LIME)
    s.disc(131, 20, 5, RED, INK)
    s.p(WHITE, (129, 18))
    s.r(130, 25, 3, 8, GREYL)
    s.box(122, 33, 19, 7, '#26243f', INK, '#54577a')
    s.r(136, 35, 3, 2, AMBER)
    # somebody who cannot choose, and somebody who has
    s.cast('showcase/cast-cat', 50, 87, t)
    s.cast('showcase/cast-bunny', 92, 87, (t + 4) % 8)
    return s


@scene('which', 8)
def which(t):
    s = Scene()
    s.night(80, 5)
    # a tall house of many windows
    s.box(66, 4, 78, 76, '#4a2431', INK)
    s.r(62, 2, 86, 4, '#7d6d9c')
    s.r(62, 6, 86, 1, INK)
    for y in range(10, 80, 4):
        s.r(67, y, 76, 1, '#3a1a26')
    for j in range(3):
        for i in range(3):
            x, y = 71 + i * 24, 11 + j * 22
            on = (i, j) == (1, 1)
            s.box(x, y, 20, 17, AMBER if on else '#1c2147', INK)
            if on:
                s.glow(x + 10, y + 4, 14, 14, GOLD, 1.4, (x + 1, y + 1, x + 19, y + 16))
            else:
                s.l(x + 3, y + 13, x + 11, y + 3, '#2c3470')
                s.l(x + 7, y + 13, x + 15, y + 3, '#2c3470')
                s.r(x + 9, y + 1, 1, 15, '#0b0b1e')
            s.r(x - 1, y + 17, 22, 2, '#8f94b8')
    # the one that answers
    s.soft(97, 35, 16, 12, BEIGE, INK, BEIGEL)
    s.box(99, 37, 12, 8, LIME)
    s.r(102, 39, 1, 2, '#0d3a06')
    s.r(107, 39, 1, 2, '#0d3a06')
    s.r(103, 42, 4, 1, '#0d3a06')
    s.r(101, 47, 8, 2, BEIGED)
    s.wire([(56, 42), (94, 42)])
    x = (56, 62, 68, 74, 80, 86, 90, 90)[t]
    s.r(x - 1, 41, 4, 4, WHITE)
    s.cast('showcase/cast-bunny', 16, 88, t)
    s.bubble(14, 16, 42, 20, WHITE, 'left')
    s.text(21, 23, 'Hello', NAVY)
    s.wire([(50, 34), (50, 42)])
    s.wire([(50, 42), (56, 42)])
    return s


@scene('slow', 8)
def slow(t):
    s = Scene()
    s.room('#1d3560', '#2f5a8f', '#5c93c0', 70, 'stripe', 80)
    s.lampshade(80)
    s.rug(80, 78, 132, '#6b2d5a', '#c2609a')
    s.box(10, 62, 140, 5, WOODL, INK, GOLD)
    for x in (16, 78, 140):
        s.r(x, 67, 4, 18, WOODD)
    s.computer(16, 62, 'sleep')
    for i in range(3):
        if (t // 2) >= i:
            s.zed(32 + i * 6, 26 - i * 8, WHITE, i > 0)
    s.p(WHITE, (34, 30)) if t < 2 else None
    s.computer(66, 62, 'busy' if t % 2 else 'laugh')
    s.r(64, 60, 30, 2, GREYDD)
    for i in range(6):
        s.p(WHITE if (i + t) % 3 else LIME, (67 + i * 4, 60))
    for k in range(3):
        s.box(70 + k * 2, 24 - k * 4, 18, 9, PAPER, INK)
        s.r(73 + k * 2, 27 - k * 4, 10, 1, NAVY)
    s.computer(114, 62, 'busy', screen='#1c4fd8')
    s.box(118, 45, 18, 5, INK, WHITE)
    s.r(119, 46, [3, 5, 7, 9, 11, 13, 15, 16][t], 3, LIME)
    s.art(['ooooooo', 'oWWWWWo', '.oyyyo.', '..oyo..', '..oyo..', '.oWyWo.', 'oWyyyWo', 'ooooooo'], {'o': INK, 'W': '#cdeaf4', 'y': AMBER}, 124, 26)
    return s


@scene('trust', 8)
def trust(t):
    s = Scene()
    s.room('#2a1650', '#4b2a80', '#7a4fb8', 72, 'diamond', 80)
    s.shelf(20, 100, 60, 4)
    for i, c in enumerate((RED, SKY, '#3fbf3a', AMBER, '#d48bff', RED, SKY, BEIGE, '#3fbf3a')):
        h = 11 + i * 5 % 4
        s.box(104 + i * 5, 20 - h, 5, h, c, INK)
    s.cast('showcase/cast-wizard', 18, 84, t)
    # the ball that knows it all
    s.glow(80, 58, 22, 20, '#d48bff', .9)
    s.disc(80, 58, 11, '#5a8fff', INK)
    s.disc(80, 60, 8, '#8fd0ff')
    s.disc(76, 53, 2, WHITE)
    s.art(['.ww.', 'w..w', '..w.', '....', '..w.'] if t % 4 < 2 else ['..w.', '..w.', '..w.', '....', '..w.'], {'w': NAVY}, 78, 57)
    s.poly([(72, 74), (75, 69), (86, 69), (89, 74)], GOLD, INK)
    s.r(70, 74, 21, 12, WOOD)
    s.r(70, 74, 21, 2, WOODL)
    s.cast('showcase/cast-frog', 96, 80, (3, 4, 4, 3, 3, 0, 3, 4)[t])
    # and the book that checks it
    s.box(100, 70, 44, 15, RED, INK)
    s.box(102, 67, 20, 16, PAPER, INK)
    s.box(121, 67, 21, 16, PAPER, INK)
    s.text(104, 71, 'A-Z', NAVY)
    for y in (71, 74, 77):
        s.r(125, y, 8, 1, GREYD)
    s.art(['....g', '...gg', 'g.gg.', 'ggg..', '.g...'], {'g': LIMED}, 134, 72)
    return s


@scene('who', 8)
def who(t):
    s = Scene()
    s.night(74, 17, (24, 14))
    s.glow(80, 60, 90, 40, '#6b4a6a', .5)
    # the hall of the community
    s.box(28, 38, 104, 38, '#7a4a35', INK)
    for y in range(42, 76, 4):
        s.r(29, y, 102, 1, '#5f3727')
    s.poly([(22, 38), (80, 10), (138, 38)], '#33285e', INK)
    for i in range(6, 28, 5):
        s.l(80 - i * 2, 10 + i, 80 + i * 2, 10 + i, '#463880')
    s.disc(80, 28, 6, GOLD, INK)
    s.heart(76, 25, RED, PINK, REDD)
    s.r(80, 0, 1, 10, GREYL)
    s.art([['LLLLLLL.', 'LLLLLLLL', '.LLLLLL.', '..LLLLL.'], ['.LLLLLL.', 'LLLLLLLL', 'LLLLLLL.', 'LLL.....']][t % 2], {'L': LIME}, 81, 1)
    for x in (36, 54, 98, 116):
        s.box(x, 46, 11, 19, AMBER, INK)
        s.glow(x + 5, 48, 8, 16, GOLD, 1.3, (x + 1, 47, x + 10, 64))
        s.r(x + 5, 47, 1, 17, WOODD)
        s.r(x + 1, 54, 9, 1, WOODD)
    s.box(70, 48, 21, 28, WOODD, INK)
    s.box(72, 50, 8, 26, WOOD, WOODDD, WOODL)
    s.box(81, 50, 8, 26, WOOD, WOODDD, WOODL)
    s.p(GOLD, (78, 63), (82, 63))
    s.r(66, 76, 29, 2, '#8f94b8')
    s.r(62, 78, 37, 2, '#6f7499')
    # who comes to the hall tonight
    s.cast('showcase/cast-bunny', 16, 88, t)
    s.cast('showcase/cast-robot', 104, 88, (t + 3) % 8)
    return s


@scene('words', 4, 1.2)
def words(t):
    s = Scene()
    s.r(0, 0, W, H, '#b07a45')
    n = 5
    for _ in range(420):
        n = (n * 1103515245 + 12345) & 0x7fffffff
        s.p(('#9a6535', '#c79058', '#8a5629')[(n >> 4) % 3], ((n >> 8) % W, (n >> 16) % H))
    s.r(0, 0, W, 4, WOODD)
    s.r(0, H - 4, W, 4, WOODD)
    s.r(0, 4, W, 1, WOODDD)
    # one ring, seven tags
    s.disc(80, 14, 9, GREYL, INK)
    s.disc(80, 14, 6, '#b07a45', INK)
    s.r(14, 25, 132, 3, INK)
    s.r(15, 26, 130, 1, GREYL)
    s.r(79, 22, 3, 4, GREYL)
    cols = ('#d9ffd0', '#ffd9e0', '#d9f0ff', '#fff3a8', '#ffe0b8', '#e8d9ff', '#ffc9c9')
    for i, c in enumerate(cols):
        dx = (0, 1, 0, -1)[(t + i) % 4]
        x = 14 + i * 19
        y = 32 + (4 if i % 2 else 0)
        s.r(x + 8, 27, 1, y - 25, GREYDD)
        x += dx
        s.poly([(x, y + 5), (x + 5, y), (x + 12, y), (x + 17, y + 5), (x + 17, y + 36), (x, y + 36)], c, INK)
        s.disc(x + 8, y + 4, 1, '#b07a45', INK)
        cx, cy = x + 8, y + 20
        if i == 0:  # model: a head that thinks
            s.disc(cx, cy, 6, LIME, INK)
            s.r(cx - 3, cy - 1, 2, 2, INK)
            s.r(cx + 2, cy - 1, 2, 2, INK)
            s.r(cx - 2, cy + 3, 5, 1, INK)
        elif i == 1:  # token: a tile with letters
            s.box(cx - 6, cy - 5, 13, 11, PAPER, INK)
            s.art(['.a..b.b', 'a.a.b.b', 'aaa.bbb', 'a.a.b.b'], {'a': INK, 'b': RED}, cx - 3, cy - 2)
        elif i == 2:  # box: a computer
            s.soft(cx - 7, cy - 6, 15, 11, BEIGE)
            s.box(cx - 5, cy - 4, 11, 7, LIME)
            s.r(cx - 3, cy + 5, 7, 2, INK)
        elif i == 3:  # gateway: a gate, and the way through it
            s.soft(cx - 7, cy - 8, 15, 16, '#8f94b8', INK, WHITE)
            s.r(cx - 3, cy - 3, 7, 11, INK)
            s.r(cx - 2, cy - 4, 5, 1, INK)
            s.r(cx - 1, cy - 1, 3, 9, LIME)
        elif i == 4:
            s.key(cx - 7, cy - 3)
        elif i == 5:  # invite: a letter
            s.letter(cx - 7, cy - 5, 15, 11)
        elif i == 6:
            s.heart(cx - 4, cy - 4)
        s.r(x + 3, y + 31, 12, 1, GREYD)
    return s


@scene('children', 8)
def children(t):
    s = Scene()
    s.room('#7a3a1f', '#c9702f', '#f0a850', 68, 'diamond', 62)
    s.lampshade(62)
    # a sofa for two
    s.soft(18, 38, 86, 32, '#2f5a8f', INK, '#5c93c0')
    s.soft(12, 48, 12, 30, '#3a6da8', INK, '#6fa8d8')
    s.soft(98, 48, 12, 30, '#3a6da8', INK, '#6fa8d8')
    s.box(23, 62, 76, 14, '#3a6da8', INK, '#6fa8d8')
    s.r(61, 63, 1, 12, INK)
    s.r(18, 76, 4, 4, WOODDD)
    s.r(100, 76, 4, 4, WOODDD)
    s.cast('showcase/cast-bear', 26, 72, t)
    s.cast('showcase/cast-bunny', 62, 72, (t + 4) % 8)
    # what they look at together
    s.box(112, 66, 40, 5, WOODL, INK, GOLD)
    s.r(116, 71, 4, 16, WOODD)
    s.r(143, 71, 4, 16, WOODD)
    s.computer(116, 66, 'laugh' if t in (2, 3, 6) else 'smile')
    # a mug
    s.box(143, 57, 7, 9, SKY, INK)
    s.r(150, 59, 2, 4, INK)
    s.p(WHITE, *[((145, 53), (146, 51), (145, 49)), ((146, 53), (145, 51), (146, 49))][t % 2])
    return s


@scene('kept', 8)
def kept(t):
    s = Scene()
    s.room('#0c3a34', '#15665a', '#3f9c80', 76, 'stripe', 80)
    s.r(24, 6, 96, 84, '#07241f')
    s.box(20, 4, 96, 88, WHITE, INK)
    for y in range(8, 90, 8):
        s.disc(24, y, 1, '#0c3a34')
        s.disc(111, y, 1, '#0c3a34')
    s.r(28, 5, 1, 85, '#c9d4ff')
    s.r(107, 5, 1, 85, '#c9d4ff')
    for i, (one, two) in enumerate(((20, 14), (12, 22), (24, 10), (16, 18))):
        y = 10 + i * 20
        s.r(29, y + 13, 78, 1, '#c9d4ff')
        s.disc(38, y + 4, 5, WHITE, NAVY)
        s.r(38, y + 1, 1, 4, NAVY)
        s.r(38, y + 4, 3, 1, NAVY)
        s.r(48, y + 3, one, 3, '#7f8fd8')
        s.r(48 + one + 4, y + 3, two, 3, '#b9c4f2')
        s.art(['.....g', '....gg', 'g..gg.', 'gggg..', '.gg...'], {'g': LIMED}, 97, y + 2)
    # a glass that finds numbers alone
    gx, gy = [(108, 30), (109, 32), (110, 36), (110, 42), (109, 46), (110, 42), (110, 36), (109, 32)][t]
    s.l(gx + 11, gy + 11, gx + 24, gy + 25, INK, 7)
    s.l(gx + 11, gy + 11, gx + 24, gy + 25, WOODL, 4)
    s.disc(gx, gy, 17, INK)
    s.disc(gx, gy, 15, GOLD)
    s.disc(gx, gy, 13, '#d9f0ff')
    s.text(gx - 8, gy - 3, '123', NAVY)
    s.p(WHITE, (gx - 8, gy - 7), (gx - 9, gy - 6), (gx - 7, gy - 8), (gx - 6, gy - 9))
    return s


@scene('rules', 8)
def rules(t):
    s = Scene()
    s.r(0, 0, W, H, '#2b2a4a')
    for j, y in enumerate(range(0, 76, 13)):
        s.r(0, y, W, 1, '#1a1933')
        for x in range(-10 + j % 2 * 14, W, 28):
            s.r(x, y, 1, 13, '#1a1933')
            s.r(x + 1, y + 1, 26, 1, '#3d3b66')
    s.glow(80, 40, 90, 60, '#4a4478', .5)
    s.r(0, 76, W, 14, '#453a63')
    s.r(0, 76, W, 1, '#7d6d9c')
    s.cast('showcase/cast-knight', 22, 84, t)
    # five lines
    s.r(80, 14, 58, 66, '#15142b')
    s.box(76, 12, 60, 64, PAPER, INK)
    for y in (8, 73):
        s.soft(71, y, 70, 8, '#efe0b0', INK, WHITE, BEIGED)
        s.r(69, y + 1, 3, 6, WOOD)
        s.r(140, y + 1, 3, 6, WOOD)
    for i in range(5):
        y = 20 + i * 10
        s.text(82, y, str(i + 1), REDD)
        s.r(91, y + 1, (38, 32, 36, 28, 34)[i], 2, '#54577a')
        s.r(91, y + 5, (24, 36, 20, 34, 26)[i], 1, '#a09c90')
    return s


@scene('join', 4, 1.2)
def join(t):
    s = Scene()
    s.r(0, 0, W, H, CREAM)
    s.r(0, 0, W, H, '#fff3d6')
    cells = ((14, 3), (82, 3), (14, 47), (82, 47))
    cols = ('#1c2147', '#8c3a5a', '#1f6a70', '#4a3390')
    for i, ((x, y), c) in enumerate(zip(cells, cols)):
        s.box(x, y, 64, 40, c, INK)
        s.glow(x + 32, y + 20, 34, 24, ('#33408f', '#c25a7a', '#3f9c80', '#7d5cc8')[i], .8, (x + 1, y + 1, x + 63, y + 39))
    x, y = cells[0]
    s.r(x + 1, y + 34, 62, 5, WOOD)
    s.computer(x + 20, y + 35, 'blink' if t == 2 else 'smile')
    s.spark(x + 12, y + 12, GOLD, 3)
    s.spark(x + 54, y + 16, GOLD, 2)
    x, y = cells[1]
    dy = 1 if t % 2 else 0
    s.box(x + 14, y + 6 + dy, 36, 18, PAPER, INK)
    s.text(x + 21, y + 9 + dy, 'CODE', REDD)
    s.box(x + 9, y + 18 + dy, 46, 18, '#ffe0b8', INK)
    s.l(x + 10, y + 35 + dy, x + 26, y + 26 + dy, AMBERD)
    s.l(x + 53, y + 35 + dy, x + 37, y + 26 + dy, AMBERD)
    s.l(x + 10, y + 19 + dy, x + 31, y + 29 + dy, AMBERD)
    s.l(x + 53, y + 19 + dy, x + 32, y + 29 + dy, AMBERD)
    x, y = cells[2]
    s.soft(x + 8, y + 8, 48, 26, WHITE, INK)
    s.r(x + 9, y + 9, 46, 8, BLUE)
    s.r(x + 20, y + 12, 24, 2, WHITE)
    s.text(x + 32 - s.wide('Teapot') // 2, y + 21, 'Teapot', NAVY)
    x, y = cells[3]
    s.box(x + 6, y + 6, 52, 29, '#000000', GREYD)
    s.text(x + 11, y + 12, '> run', LIME)
    if t % 2 == 0:
        s.r(x + 44, y + 11, 5, 8, LIME)
    s.r(x + 11, y + 25, 30, 1, LIMED)
    s.r(x + 11, y + 28, 22, 1, LIMED)
    for i, (x, y) in enumerate(cells):
        s.soft(x - 3, y - 2, 12, 12, GOLD, INK)
        s.text(x + (1 if i else 2), y, str(i + 1), INK)
    return s


@scene('safe', 8)
def safe(t):
    s = Scene()
    s.night(78, 29)
    # a house front: the door stays shut
    s.box(44, 2, 104, 78, '#3a5a78', INK)
    for y in range(6, 78, 5):
        s.r(45, y, 102, 1, '#2d4760')
    s.box(58, 16, 34, 64, '#16243a', INK)
    s.box(61, 19, 28, 61, RED, INK, PINK, REDD)
    s.box(65, 24, 20, 20, '#b02a45', REDD)
    s.box(65, 50, 20, 24, '#b02a45', REDD)
    s.disc(84, 47, 2, GOLD, INK)
    s.box(68, 27, 14, 14, GOLD, INK)
    s.r(72, 23, 1, 5, INK)
    s.r(77, 23, 1, 5, INK)
    s.r(73, 22, 4, 1, INK)
    s.r(74, 32, 2, 5, INK)
    s.r(54, 80, 42, 3, '#8f94b8')
    # one slot for letters
    s.box(102, 38, 38, 20, '#8f94b8', INK, WHITE, '#54577a')
    s.box(106, 44, 30, 6, INK, INK)
    s.r(107, 52, 28, 1, '#54577a')
    s.box(104, 8, 34, 22, AMBER, INK)
    s.glow(121, 12, 26, 20, GOLD, 1.3, (105, 9, 137, 29))
    s.soft(112, 13, 18, 13, BEIGE)
    s.box(114, 15, 14, 9, LIME)
    s.r(118, 17, 1, 3, '#0d3a06')
    s.r(124, 17, 1, 3, '#0d3a06')
    s.r(119, 21, 5, 1, '#0d3a06')
    s.r(103, 28, 36, 3, WHITE)
    # a letter goes in, an answer comes out
    if t < 4:
        y = [62, 58, 52, 46][t]
        c, seal = PAPER, RED
    else:
        y = [46, 52, 58, 62][t - 4]
        c, seal = '#c9ffb8', LIMED
    if y > 49:
        s.letter(110, y, 22, 14, c, seal)
        if y < 58:
            s.r(107, 45, 28, 4, INK)
    else:
        s.r(112, 47, 18, 2, c)
    # a stranger, outside
    s.cast('showcase/cast-ghost', 6, 82, t)
    return s


@scene('power', 8, 1.3)
def power(t):
    s = Scene()
    s.room('#5a3a1a', '#9c6a2c', '#d8a050', 68, 'stripe', 100)
    busy = 4 <= t <= 6
    # the meter
    s.r(18, 12, 44, 46, '#3a2410')
    s.box(14, 8, 44, 48, GREY, INK, WHITE, GREYD)
    s.disc(36, 31, 18, INK)
    s.disc(36, 31, 16, PAPER)
    for a, c in ((195, LIMED), (220, LIMED), (245, LIMED), (270, AMBERD), (295, AMBERD), (320, RED), (345, RED)):
        r = math.radians(a)
        s.r(round(36 + 12 * math.cos(r)) - 1, round(33 + 12 * math.sin(r)) - 1, 3, 3, c)
    a = math.radians((214, 209, 214, 240, 296, 306, 292, 240)[t])
    s.l(36, 35, round(36 + 11 * math.cos(a)), round(35 + 11 * math.sin(a)), INK, 2)
    s.disc(36, 35, 2, RED, INK)
    s.r(28, 44, 17, 2, INK)
    # the computer on the cupboard, and the cat on its warm case
    s.box(64, 62, 84, 5, WOODL, INK, GOLD)
    s.r(68, 67, 76, 23, WOODD)
    s.box(70, 69, 35, 18, WOOD, WOODDD, WOODL)
    s.box(107, 69, 35, 18, WOOD, WOODDD, WOODL)
    s.computer(68, 62, 'laugh' if busy else 'smile')
    s.box(97, 40, 46, 22, BEIGE, INK, BEIGEL, BEIGED)
    s.r(101, 45, 18, 1, BEIGED)
    s.r(101, 48, 18, 1, BEIGED)
    s.r(135, 56, 4, 3, LIME if busy else LIMED)
    s.put(picture('showcase/cat-box').crop((86 if busy else 0, 0, 172 if busy else 86, 30)), 62, 11)
    if not busy:
        s.zed(138, 4 - (t % 2), WHITE, True)
        s.zed(132, 0 + (t % 2), WHITE)
    if t in (3, 4, 5):
        y = {3: 12, 4: 18, 5: 22}[t]
        s.bubble(62, y, 17, 12, WHITE, 'left')
        s.text(68, y + 2, '?', NAVY)
    return s


@scene('get', 8)
def get(t):
    s = Scene()
    s.r(0, 0, W, 72, '#0a0b36')
    s.fade(0, 0, W, 72, '#12143f', '#3a2470')
    for x, k in ((30, .5), (130, .5), (80, .7)):
        s.glow(x, 0, 34, 84, '#7d5cc8', k)
    # bunting
    for i, x in enumerate(range(0, W, 16)):
        y = 4 + (1 if i % 2 else 3)
        s.l(x, 4, x + 16, 5, WHITE)
        s.poly([(x + 3, 5), (x + 12, 5), (x + 7, 14)], (RED, GOLD, LIME, SKY)[i % 4], INK)
    s.r(0, 72, W, 18, '#8a4f26')
    s.r(0, 72, W, 1, WOODDD)
    s.r(0, 80, W, 1, '#6b3a1b')
    # a podium for the one in the cape
    s.box(22, 70, 78, 16, '#54577a', INK, '#8f94b8')
    s.r(18, 84, 86, 6, '#3d3f63')
    s.cast('figures/hero-pc', 16, 71, t, False, 144)
    s.cast('showcase/bunny-cheer', 108, 84, t, True, 100)
    # the badge
    s.poly([(83, 52), (79, 66), (84, 63), (88, 67), (90, 52)], RED, INK)
    s.disc(86, 48, 8, GOLD, INK)
    s.heart(82, 45, RED, PINK, REDD)
    if t % 4 < 2:
        s.spark(96, 38, WHITE, 3)
    else:
        s.spark(76, 38, WHITE, 2)
    return s


@scene('stop', 4, 1.0)
def stop(t):
    s = Scene()
    s.room('#1f4a3a', '#3a7a55', '#74b07a', 70, 'diamond', 80)
    # three times the same computer
    s.box(8, 64, 40, 5, WOODL, INK, GOLD)
    s.r(13, 69, 4, 18, WOODD)
    s.r(39, 69, 4, 18, WOODD)
    s.computer(15, 64, 'laugh' if t % 2 else 'smile')
    # in bed, under a blanket
    s.box(54, 58, 44, 12, PAPER, INK)
    s.box(51, 44, 4, 38, WOOD, INK, WOODL)
    s.box(96, 56, 4, 26, WOOD, INK, WOODL)
    s.computer(61, 65, 'sleep')
    s.box(55, 60, 41, 16, '#7a4fb8', INK, '#b08be0')
    for x in range(58, 94, 8):
        s.r(x, 63, 3, 3, '#ffd23c')
        s.r(x + 4, 69, 3, 3, '#ffd23c')
    s.zed(88, 32 - t % 2, WHITE, True)
    s.zed(94, 25 - t % 2, WHITE)
    # and off it goes
    s.box(118, 14, 28, 58, '#5fb0e8', INK)
    s.fade(119, 15, 26, 50, '#46b0ff', '#c9ecff')
    s.r(119, 60, 26, 11, '#3f8f4a')
    s.disc(138, 24, 3, GOLD)
    s.r(114, 11, 36, 4, WOODD)
    s.r(114, 11, 4, 61, WOODD)
    s.r(146, 11, 4, 61, WOODD)
    a = -4 if t % 2 else 0
    s.l(110, 71, 105, 65 + a, INK, 3)
    s.disc(105, 63 + a, 2, BEIGEL, INK)
    s.computer(110, 82, 'smile')
    for x in (116, 127):
        s.r(x, 82, 3, 5, INK)
        s.r(x - 1, 86, 6, 2, INK)
    s.box(136, 74, 15, 12, '#b8651f', INK, WOODL)
    s.r(141, 71, 5, 1, INK)
    s.p(INK, (140, 72), (146, 72), (140, 73), (146, 73))
    s.r(142, 75, 3, 10, GOLD)
    return s


@scene('model', 4, 1.2)
def model(t):
    s = Scene()
    s.panels()
    s.glow(66, 44, 70, 46, '#1c3fb0', .7)
    s.shelf(74, 0, 109, 8)
    s.r(0, 82, 109, 4, '#060d44')
    face = lambda x, y: (s.r(x, y, 2, 3, INK), s.r(x + 6, y, 2, 3, INK), s.r(x + 1, y + 5, 6, 1, INK), s.p(INK, (x, y + 4), (x + 7, y + 4)))
    for x, w, h, c, hi, lo in ((26, 19, 22, '#ffb84a', GOLD, AMBERD), (48, 24, 36, '#46b0ff', '#a8dcff', BLUE), (75, 31, 56, '#ff6f9a', '#ffc0d4', REDD)):
        s.box(x, 74 - h, w, h, c, INK, hi, lo)
        s.r(x + 1, 74 - h + 5, w - 2, 1, lo)
        s.soft(x + w // 2 - 7, 74 - h // 2 - 4, 15, 13, WHITE, INK)
        face(x + w // 2 - 4, 74 - h // 2 - 1)
    # the tape
    s.box(14, 10, 8, 64, GOLD, INK)
    for i, y in enumerate(range(14, 73, 4)):
        s.r(15, y, 5 if i % 3 == 0 else 3, 1, INK)
    y = [52, 38, 18, 38][t]
    s.poly([(23, y), (27, y - 3), (27, y + 3)], RED, INK)
    # the fourth is for another kind of work
    s.r(109, 0, 1, 90, '#060d44')
    s.r(110, 74, 50, 16, '#453a63')
    s.r(110, 74, 50, 1, '#7d6d9c')
    s.box(115, 50, 28, 32, GREY, INK, WHITE, GREYD)
    s.text(121, 56, '0 1', GREYDD)
    s.text(121, 68, '1 0', GREYDD)
    s.box(112, 34, 34, 13, PAPER, INK)
    s.text(115, 37, 'embed', REDD)
    return s


@scene('no-install', 4, 1.0)
def no_install(t):
    s = Scene()
    s.night(80, 41)
    s.box(14, 2, 132, 78, '#33285e', INK)
    for y in range(6, 78, 4):
        s.r(15, y, 130, 1, '#2a204f')

    def tab(x, y, w, h, on):
        face, bar = (GREY, NAVY) if on else ('#5a5d80', '#23254a')
        s.soft(x + 3, y - 6, 20, 8, face, INK, WHITE if on else None)
        s.r(x + 7, y - 3, 12, 2, bar)
        s.box(x, y, w, h, face, INK, WHITE if on else '#7d80a8')
        s.r(x + 3, y + 3, w - 6, 4, WHITE if on else '#3a3d66')
        s.box(x + 3, y + 9, w - 6, h - 12, AMBER if on else '#14163c', INK)
        if on:
            s.glow(x + w // 2, y + 14, w // 2, h // 2, GOLD, 1.4, (x + 4, y + 10, x + w - 4, y + h - 4))
    tab(20, 12, 30, 26, False)
    tab(110, 12, 30, 26, False)
    tab(20, 50, 30, 26, False)
    tab(110, 50, 30, 26, False)
    s.glow(80, 44, 46, 44, '#8a5a6a', .8, (15, 3, 145, 79))
    tab(56, 18, 48, 54, True)
    s.computer(67, 68, 'laugh' if t == 2 else 'blink' if t == 3 else 'smile')
    if t % 2:
        s.heart(92, 31, RED, PINK, REDD)
    else:
        s.heart(92, 33, RED, PINK, REDD)
    return s


@scene('trouble', 8)
def trouble(t):
    s = Scene()
    s.room('#3a2a55', '#6a4a80', '#a87aa8', 70, 'stripe', 56)
    s.lampshade(56)
    s.cast('showcase/cast-raccoon', 16, 84, t)
    # an open tower with its insides in sight
    s.box(84, 58, 66, 5, WOODL, INK, GOLD)
    s.r(96, 63, 4, 24, WOODD)
    s.r(142, 63, 4, 24, WOODD)
    s.box(90, 22, 26, 36, BEIGE, INK, BEIGEL, BEIGED)
    s.box(93, 25, 20, 30, '#14432a', INK)
    for y in (29, 34, 39):
        s.r(95, y, 10, 2, LIMED)
        s.r(107, y, 4, 2, GOLD)
    s.disc(99, 48, 4, GREYL, INK)
    s.p(INK, (99, 46), (99, 50), (97, 48), (101, 48))
    s.computer(119, 58, 'sleep')
    s.bubble(122, 12, 17, 16, WHITE, 'left')
    s.text(128, 16, '?', NAVY)
    # the socket, and the plug that lies on the floor
    s.box(82, 64, 11, 13, PAPER, INK, WHITE, BEIGED)
    s.r(85, 68, 1, 4, INK)
    s.r(89, 68, 1, 4, INK)
    s.l(132, 58, 134, 74, INK, 2)
    s.l(134, 74, 118, 82, INK, 2)
    s.box(106, 77, 12, 9, '#23254a', INK, '#6d74c9')
    s.r(101, 79, 5, 1, WHITE)
    s.r(101, 83, 5, 1, WHITE)
    if t in (0, 1, 4, 5):
        s.spark(97, 74, GOLD, 2)
        s.spark(95, 82, WHITE, 1)
    return s


@scene('show', 8)
def show(t):
    s = Scene()
    s.panels()
    s.glow(98, 34, 80, 50, '#1c3fb0', .8)
    s.shelf(50, 56, 104, 7)
    s.r(56, 57, 104, 4, '#060d44')
    # what stands there, and the free place
    s.box(60, 14, 24, 36, '#3f8f4a', INK, '#9be08a', '#245c30')
    s.disc(72, 28, 6, GOLD, INK)
    s.r(61, 45, 22, 3, LIME)
    s.box(122, 18, 26, 32, RED, INK, PINK, REDD)
    s.poly([(130, 26), (130, 40), (142, 33)], WHITE, INK)
    c = GOLD if t % 4 < 2 else WHITE
    for x in range(91, 116, 4):
        s.r(x, 13, 2, 1, c)
        s.r(x, 48, 2, 1, c)
    for y in range(13, 48, 4):
        s.r(90, y, 1, 2, c)
        s.r(115, y, 1, 2, c)
    s.r(102, 25, 3, 11, c)
    s.r(98, 29, 11, 3, c)
    # the bunny brings a box, a book and a record
    s.r(0, 80, W, 10, '#453a63')
    s.r(0, 80, W, 1, '#7d6d9c')
    s.cast('showcase/cast-bunny', 16, 86, t)
    y = 1 if t in (2, 3, 6, 7) else 0
    s.box(38, 60 + y, 24, 8, '#d48bff', INK, WHITE)
    s.r(41, 63 + y, 14, 1, '#4d1575')
    s.box(36, 68 + y, 28, 16, '#ff8a3c', INK, GOLD, AMBERD)
    s.r(37, 79 + y, 26, 3, LIME)
    s.disc(50, 53 + y, 7, '#1a1b30', INK)
    s.disc(50, 53 + y, 2, RED)
    return s


@scene('change', 8)
def change(t):
    s = Scene()
    s.panels()
    s.glow(60, 34, 80, 50, '#1c3fb0', .8)
    s.shelf(56, 0, 104, 7)
    s.r(0, 63, 104, 4, '#060d44')
    s.box(14, 20, 24, 36, '#3f8f4a', INK, '#9be08a', '#245c30')
    s.disc(26, 34, 6, GOLD, INK)
    s.r(15, 51, 22, 3, LIME)
    s.box(42, 24, 24, 32, RED, INK, PINK, REDD)
    s.poly([(49, 32), (49, 46), (60, 39)], WHITE, INK)
    # the empty place, in dust
    for x in range(72, 98, 4):
        s.p('#5c7be0', (x, 55), (x + 1, 55))
    s.r(0, 80, W, 10, '#453a63')
    s.r(0, 80, W, 1, '#7d6d9c')
    s.cast('showcase/cast-robot', 104, 86, t, True)
    dy = [0, 0, 1, 1, 0, 0, 1, 1][t]
    s.box(82, 38 + dy, 28, 34, '#8b2fc9', INK, '#d48bff', '#4d1575')
    s.r(83, 66 + dy, 26, 3, LIME)
    s.disc(96, 50 + dy, 6, SKY, INK)
    s.p(WHITE, (94, 48 + dy))
    s.box(107, 58 + dy, 6, 6, '#e07a2c', INK)
    # its key hangs from the lid
    s.r(86, 38 + dy, 1, 6, WHITE)
    s.key(72 + (1 if t % 4 < 2 else 0), 43 + dy)
    return s


@scene('api', 8)
def api(t):
    s = Scene()
    s.r(0, 0, W, H, '#0b1a50')
    for x in range(0, W, 8):
        s.r(x, 0, 1, H, '#10226a')
    for y in range(1, H, 8):
        s.r(0, y, W, 1, '#10226a')
    s.glow(92, 44, 46, 44, '#1c4fd8', .7)
    gap = [10, 10, 8, 4, 0, 0, 0, 6][t]
    # the socket
    s.box(94, 14, 52, 62, BEIGE, INK, BEIGEL, BEIGED)
    s.box(99, 19, 42, 34, BEIGEL, BEIGED)
    s.r(99, 27, 8, 5, INK)
    s.r(99, 40, 8, 5, INK)
    s.text(109, 29, '/v1', NAVY, None, 2)
    s.box(99, 58, 42, 12, '#02031a', INK)
    s.text(103, 60, 'ready' if gap else 'hello', LIME if gap else WHITE)
    s.disc(136, 64, 2, LIME if not gap else LIMED)
    # the plug
    x = 80 - gap
    s.l(0, 36, x - 44, 36, INK, 6)
    s.l(0, 36, x - 44, 36, '#54577a', 4)
    s.box(x - 46, 30, 6, 13, '#23254a', INK)
    s.soft(x - 42, 20, 48, 32, '#26243f', INK, '#8f94b8', '#0b0b1e')
    s.text(x - 30, 25, 'your', WHITE)
    s.text(x - 30, 38, 'code', LIME)
    s.box(x + 5, 26, 14 if gap else 16, 6, GREYL, INK, WHITE)
    s.box(x + 5, 40, 14 if gap else 16, 6, GREYL, INK, WHITE)
    if not gap and t % 2 == 0:
        for px, py in ((88, 12), (82, 18), (88, 56), (80, 60)):
            s.spark(px, py, GOLD, 2)
    return s


@scene('limits', 8, 1.2)
def limits(t):
    s = Scene()
    s.room('#0f4a5a', '#2a8a96', '#7fc8c0', 60, 'diamond', 56)
    for y in range(0, 56, 10):
        s.r(0, y, W, 1, '#1d6a78')
    for y in range(0, 56, 10):
        for x in range((y // 10 % 2) * 8, W, 16):
            s.r(x, y, 1, 10, '#1d6a78')
    s.r(0, 56, W, 34, WOOD)
    s.r(0, 66, W, 4, WOODL)
    s.r(0, 66, W, 1, GOLD)
    s.r(0, 56, W, 10, '#c9ced9')
    s.r(0, 56, W, 1, WHITE)
    s.r(0, 65, W, 1, GREYD)
    # the tap
    s.box(0, 14, 34, 9, GREYL, INK, WHITE, GREYD)
    s.box(20, 8, 8, 7, GREY, INK, WHITE)
    s.box(14, 4, 20, 5, RED, INK, PINK, REDD)
    s.box(32, 14, 9, 15, GREYL, INK, WHITE, GREYD)

    def jug(x, level, face):
        s.r(x + 25, 42, 7, 2, INK)
        s.r(x + 30, 42, 2, 14, INK)
        s.r(x + 25, 54, 7, 2, INK)
        s.box(x, 36, 26, 28, '#cdeaf4', INK, WHITE)
        s.r(x - 2, 35, 30, 2, INK)
        s.r(x + 1, 63 - level, 24, level, BLUE)
        if level:
            s.r(x + 1, 63 - level, 24, 1, '#8fd0ff')
        for i in range(3):
            s.r(x + 20, 42 + i * 6, 5, 1, NAVY)
        c = WHITE if level > 14 else NAVY
        s.r(x + 6, 48, 2, 3, c)
        s.r(x + 13, 48, 2, 3, c)
        s.r(x + 8, 53, 5, 1, c)
    lv = [12, 14, 16, 18, 20, 22, 22, 22][t]
    jug(24, lv, 1)
    if t < 6:
        s.r(35, 29, 3, 63 - lv - 29, '#8fd0ff')
        s.r(36, 29, 1, 63 - lv - 29, WHITE)
    elif t == 6:
        s.r(36, 31, 2, 3, '#8fd0ff')
    jug(70, 0, 1)
    jug(112, 0, 1)
    return s


@scene('lost-key', 8)
def lost_key(t):
    s = Scene()
    s.r(0, 0, W, 78, '#251322')
    for j, y in enumerate(range(0, 74, 6)):
        s.r(0, y, W, 1, '#1a0c18')
        for x in range(j % 2 * 7, W, 14):
            s.r(x, y, 1, 6, '#1a0c18')
    s.pavement(74)
    s.glow(48, 30, 60, 62, '#7a4a3a', .9, (0, 0, W, 74))
    s.glow(48, 18, 30, 30, '#c9803a', .7, (0, 0, W, 74))
    s.glow(48, 80, 56, 12, '#8a6a7a', 1.2, (0, 75, W, H))
    # the lamp
    s.r(24, 20, 4, 60, INK)
    s.r(20, 78, 12, 4, INK)
    s.r(26, 14, 24, 3, INK)
    s.poly([(42, 22), (45, 15), (53, 15), (56, 22)], '#3d3f63', INK)
    s.r(44, 22, 11, 3, GOLD)
    s.cast('showcase/cast-frog', 36, 84, (3, 3, 4, 4, 0, 3, 4, 3)[t])
    # what it looks for lies behind it: a new key on the wall
    s.box(108, 14, 34, 38, WOOD, INK, WOODL, WOODD)
    s.box(111, 17, 28, 32, '#2a1650', INK)
    s.glow(125, 32, 22, 22, '#7d5cc8', 1, (112, 18, 138, 48))
    s.key(118, 24)
    s.text(117, 37, 'NEW', LIME)
    if t % 4 < 2:
        s.spark(134, 21, WHITE, 2)
    s.text(90, 24 if t % 4 < 2 else 25, '?', WHITE, None, 2)
    return s


@scene('boards', 8)
def boards(t):
    s = Scene()
    s.room('#16324a', '#2f6a8a', '#7fc0d8', 72, 'stripe', 58)
    # the notice board: four pins and no paper
    s.box(26, 10, 60, 40, WOOD, INK, WOODL, WOODD)
    s.box(29, 13, 54, 34, '#b98a50', WOODDD)
    n = 7
    for _ in range(60):
        n = (n * 1103515245 + 12345) & 0x7fffffff
        s.p(('#a2743c', '#cfa468')[n >> 5 & 1], (31 + (n >> 8) % 50, 15 + (n >> 16) % 30))
    for x, y, c in ((36, 19, RED), (75, 19, SKY), (36, 40, GOLD), (75, 40, LIME)):
        s.r(x, y, 3, 3, INK)
        s.r(x, y, 2, 2, c)
    # where a paper would hang
    for x in range(44, 70, 4):
        s.p('#8f6434', (x, 22), (x + 1, 22), (x, 38), (x + 1, 38))
    for y in range(24, 38, 4):
        s.p('#8f6434', (43, y), (43, y + 1), (70, y), (70, y + 1))
    s.cast('showcase/cast-bunny', 20, 88, t)
    # the computer with the menu, on its table
    s.r(92, 72, 56, 4, WOODL)
    s.r(92, 75, 56, 1, WOODDD)
    s.r(96, 76, 4, 14, WOODD)
    s.r(140, 76, 4, 14, WOODD)
    s.glow(120, 46, 40, 34, '#2f9a5a', .5, (88, 0, W, 72))
    s.soft(97, 24, 46, 40, BEIGE, INK, BEIGEL, BEIGED)
    s.box(101, 28, 38, 30, '#03140a', INK)
    for i, w in enumerate((18, 13, 21, 15)):
        y = 31 + i * 5
        s.r(104, y, 3, 3, LIME)
        s.r(109, y + 1, w, 1, '#7dff70')
    s.r(104, 52, 3, 1, LIME)
    if t % 4 < 2:
        s.r(109, 51, 3, 4, LIME)
    s.r(134, 60, 3, 1, LIMED)
    s.r(114, 64, 12, 5, BEIGED)
    s.soft(106, 68, 28, 4, BEIGEL, INK)
    return s


@scene('ring', 8)
def ring(t):
    s = Scene()
    s.room('#5a2e12', '#a8622a', '#e8a850', 66, 'stripe', 80)
    s.put(picture('showcase/desk-rack'), 26, -46)
    # the sign over the counter
    s.r(48, 0, 1, 8, INK)
    s.r(111, 0, 1, 8, INK)
    s.box(38, 8, 84, 17, '#05061a', INK)
    s.r(39, 9, 82, 1, LIME)
    s.r(39, 23, 82, 1, LIME)
    s.r(39, 9, 1, 15, LIME)
    s.r(120, 9, 1, 15, LIME)
    s.text(80 - s.wide('Ask a human') // 2, 13, 'Ask a human', WHITE, '#0d5a00')
    # the counter, and who sits on it
    s.r(0, 66, W, 24, WOOD)
    s.r(0, 66, W, 4, WOODL)
    s.r(0, 66, W, 1, GOLD)
    s.r(0, 70, W, 1, WOODDD)
    for x in range(-14, W, 48):
        s.box(x + 4, 75, 40, 20, WOOD, WOODDD)
        s.r(x + 6, 77, 36, 1, WOODL)
    s.cast('showcase/cast-cat', 34, 67, t)
    s.put(picture('showcase/desk-bell'), 88, 47)
    if t in (1, 2, 5):
        for a, b in (((85, 50), (81, 47)), ((102, 43), (102, 38)), ((119, 50), (123, 47))):
            s.l(*a, *b, WHITE)
    s.letter(124, 55, 18, 12)
    return s
