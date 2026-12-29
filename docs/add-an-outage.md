# Add an outage

Start from a report that the company wrote itself. If it doesn't say exactly why the system broke, choose another one.

1. **Find the one mistake.** Not "a bad configuration change", but "an empty value was read as no filter". Write it down in one sentence.
2. **Rebuild that mistake with real parts.** If it was a crash, a process has to crash. If a database did something surprising, use a database and let it do that. Leave out everything that the mistake doesn't need.
3. **Copy `internal/exhibits/cloudflare2026.go`.** It's the shortest complete one.
   - `init` registers the servers. Each one is this same program, started again with a role.
   - The run function starts them, sends traffic with `w.Load`, breaks something at one second, and lets engineers do what they really did, at a fixed time.
   - Users give up after 0.4 seconds.
4. **Say what is different** from the real outage in `Different`. There's always something.
5. **Plug in the safeguards.** Go through all twelve. For each one ask: is there a place where somebody could really have put this? If so, write the place in `Places` and build it, also when you expect it to fail. If the answer is no and that isn't obvious, say why in `Nowhere`.
6. **Run it** as it happened and with each safeguard, about five times. If the outage doesn't break every time, find out what the timing depends on.
7. **Explain the surprises** in `Why`. A test fails if a safeguard didn't stop the outage and nothing says why.
8. Add a line to `TestOutages`: how much damage it must do, which error must be in the logs, and which safeguard holds.

9. If people could have repaired it, write `Live`: the pager message, what can be looked at, and what can be done. Put in at least one tempting action that doesn't help. Leave out every name that gives the company away. Then add it to `internal/oncall` with its right and its wrong repair.

Then `museum study --times 5` and `museum page`.

## Rules that keep the comparison fair

- Every safeguard has one sentence that defines it, in `internal/world/safeguards.go`. What can be shared is written once, in `internal/world`. If an exhibit needs its own version, it has to follow the same sentence.
- The engineers' repair comes at the same moment with and without a safeguard, unless the safeguard is what lets them come earlier.
- Nothing may look at which exhibit is running in order to do better.
