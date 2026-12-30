# Outage Museum

Twelve real outages, rebuilt with real servers and small enough to run on a laptop. Then twelve common safeguards, tried on each of them, to see which would have stopped what.

**[See it live](https://builtbyshailendra.github.io/outage-museum/)**: choose a safeguard and watch the twelve lines change.

![One line for each outage. Red shows when users got no answer.](docs/museum.png)

```
docker build -t museum https://github.com/builtbyshailendra/outage-museum.git
docker run --rm museum run aws-2025
docker run --rm museum run aws-2025 --with fence
```

```
AWS, 20 October 2025: The empty address

    1.0s  one of the three workers becomes very slow
    1.7s  its old plan was applied and then deleted: the address is empty, and no worker can repair it
    6.0s  engineers set the address by hand

  █████████████████▂__________________________________________▆███████████████████
  one mark is a tenth of a second: █ all answered, _ none

  damage: 53.4 % of requests failed
```

## Get paged

```
docker run --rm -it museum oncall
```

Something breaks and your pager goes off. You can look at logs and recent changes, and you can act. Some actions help, some do nothing, and some make it worse. The outage goes on while you think. When users have been fine for five seconds, you find out which famous outage you just repaired and what the real engineers did.

An AI agent can do the same shift. `museum mcp` is a [Model Context Protocol](https://modelcontextprotocol.io) server with seven tools. For Claude Code:

```
claude mcp add outage-museum -- docker run --rm -i museum mcp
```

Then ask it to take a shift. Company names never appear before the end, because an agent that knows the name knows the answer. It may still recognise the story. Nine of the twelve outages can be repaired this way. At GitLab and GitHub the damage was done before anybody could act. The newest one, at the RIPE NCC, has no shift yet.

I haven't measured any AI model on this yet, so there's no score to quote.

## The outages

| | What broke | What runs here |
|---|---|---|
| `facebook-2010` | Servers that repaired a bad setting drowned their database, and each error caused more repairs | Web servers, a cache, PostgreSQL |
| `knight-2012` | One of eight trading servers was missed in a rollout and traded without end | Eight order routers and an exchange |
| `gitlab-2017` | The wrong database folder was emptied, and there was no backup to go back to | PostgreSQL, and the real `pg_dump` refusing to run |
| `github-2018` | A short network cut made a tool switch coasts, and saved data stayed behind | Two PostgreSQL servers that follow each other |
| `cloudflare-2019` | One slow pattern in a firewall rule used up the processors of every web server | Perl's pattern engine, with the critical part of the real pattern |
| `facebook-2021` | A command took the company network down, and DNS hid itself | Network links and DNS servers with real packets |
| `crowdstrike-2024` | A file used a 21st field and the program had 20 | Computers that crash each time they start |
| `google-2025` | A blank field in a policy crashed every checker, and then they all came back at once | A real nil pointer, and a crowd in front of a store |
| `aws-2025` | A slow worker applied an old DNS plan at the moment that another one deleted it | Three workers, a planner and a DNS server |
| `cloudflare-2025` | A permission change doubled a file, and the servers had no room for it | PostgreSQL really listing each column twice |
| `cloudflare-2026` | A clean-up job left out a value and was told to delete everything | The same empty check, and a job that really deletes |
| `ripe-2026` | A new root certificate was valid only 15 minutes after it was published, and validators threw away everything below it | A real certificate with a fast clock, Go's own certificate check, validators and routers |

Each outage is one file in [internal/exhibits](internal/exhibits). It holds the story, a link to the company's own report, what is different here, and the code that breaks.

A crash is a real process that ends. A lost row was really confirmed to a user and is really gone. The lines are counted from requests. What is scripted is the moment when something breaks, and the moment when the engineers step in.

## What came out

<!-- findings -->
1. **Four safeguards were enough for all twelve.** Roll out in steps, keep the last good version, limit what automation may touch and wait for a second copy. No smaller group did it, and five other groups of the same size would do too.
2. **Rolling out in steps stopped six, and didn't help with the other six.** It only helps when something is being rolled out. A database switching coasts, a deleted folder and a slow DNS worker aren't rollouts. Knight Capital did roll out in steps. The server it missed was the problem.
3. **Automatic undo stopped none by itself, and made one worse.** It had a place in eleven outages and made six of them shorter. At Knight Capital it raised the damage to 171%, because the old version was the dangerous one. At Google and at Facebook in 2010, undoing the change didn't undo the crowd.
4. **The worst losses raised no alarm.** In the rebuilt GitHub outage, every request was answered after the switch while saved orders were missing. At GitLab, the backups had been failing and the emails that said so were refused. An error rate sees neither.
5. **Waiting between retries stopped none.** It's about coming back, not about staying up. It thinned out the crowd at Google. At Cloudflare in 2025 it raised the damage to 118%, because servers were still waiting when a good file was already there.
<!-- /findings -->

The number is the damage that was left, compared with the outage as it happened. "Stopped" means a tenth or less. An empty place means that the safeguard had nowhere to go.

<!-- table -->
| | Roll out in steps | Try it on a copy | Keep the last good version | Undo when users hurt | Refuse old decisions | Limit what automation may touch | Retry slowly, at random | Say no when full | Stop slow work | Carry on with old data | Wait for a second copy | Practise the restore |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| **Facebook 2010** | | **stopped** 0% | **stopped** 0% | no help 97% | | | no help 93% | smaller 42% | | **stopped** 3% | | |
| **Knight Capital 2012** | no help 101% | no help 102% | no help 102% | **worse** 171% | **stopped** 0% | **stopped** 0% | | | smaller 31% | | | |
| **GitLab 2017** | | | | | | | | | | | **stopped** 0% | smaller 20% |
| **GitHub 2018** | | | | no help 100% | smaller 39% | **stopped** 0% | | | | | **stopped** 0% | |
| **Cloudflare 2019** | **stopped** 2% | no help 83% | no help 100% | smaller 15% | | | | smaller 68% | **stopped** 0% | | | |
| **Facebook 2021** | **stopped** 0% | | | smaller 12% | | **stopped** 0% | | | | smaller 45% | | |
| **CrowdStrike 2024** | **stopped** 8% | **stopped** 0% | **stopped** 2% | no help 100% | | | no help 114% | | | | | |
| **Google Cloud 2025** | **stopped** 0% | **stopped** 0% | smaller 68% | no help 100% | | | smaller 57% | smaller 43% | | **stopped** 0% | | |
| **AWS 2025** | | | **stopped** 0% | smaller 15% | **stopped** 0% | **stopped** 0% | | | **stopped** 0% | **stopped** 0% | | |
| **Cloudflare 2025** | **stopped** 2% | **stopped** 0% | **stopped** 2% | smaller 47% | | **stopped** 0% | **worse** 118% | | | | | |
| **Cloudflare 2026** | **stopped** 0% | **stopped** 0% | | smaller 17% | | smaller 24% | | | | | | |
| **RIPE NCC 2026** | | **stopped** 0% | **stopped** 0% | smaller 43% | | **stopped** 0% | | | | | | |
<!-- /table -->

The [live page](https://builtbyshailendra.github.io/outage-museum/) shows the same thing as pictures. It's one file, [docs/index.html](docs/index.html), so it also opens without a server.

## How far to trust this

- These are small rebuilds. They show that a safeguard works against this kind of failure, not that it would have saved the company that day.
- Where each safeguard plugs in was my choice, and a different choice can give a different answer. Every choice is written down in the exhibit's `Places`, and every surprising result has a reason next to it in `Why`.
- Hours are pressed into seconds. The numbers are good for comparing cells in this table, and for nothing else.
- In the real AWS outage the bad timing was luck. Here the slow worker waits for the worst moment, so that it happens every time.
- I measured what the safeguards do during an outage. What they cost on a normal day is written down for each one, but not measured.

Every case was run five times. The runs are in [results/results.json](results/results.json).

## Run it

You need Linux, Go, Perl and PostgreSQL, or Docker. (macOS lacks some of the loopback addresses that the DNS exhibits use, so use Docker there.)

```
go build -o museum .
./museum list
./museum run knight-2012 --with auto-undo    # the one that gets worse
./museum oncall 1                            # a shift, from 1 (easiest) to 9
./museum study --times 5                     # everything, about an hour
./museum page                                # put new results into the page and this file
```

`go test ./...` checks that every outage still breaks for its documented reason, with the real error in the logs, that the fitting safeguard still holds, and that every shift on call can be repaired but not with the obvious wrong idea. It takes about ten minutes.

To add an outage, see [docs/add-an-outage.md](docs/add-an-outage.md).

## Licence

MIT. The page uses the [Archivo](https://github.com/Omnibus-Type/Archivo) typeface under the SIL Open Font License. This project has nothing to do with the companies whose reports it is based on.
