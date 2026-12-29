package oncall

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Terminal lets a person work a shift with typed commands.
func Terminal(n int, in io.Reader, out io.Writer) (Result, error) {
	fmt.Fprintln(out, "Everything is fine. You're asleep.")
	d, err := Start(n)
	if err != nil {
		return Result{}, err
	}
	defer d.Close()
	fmt.Fprintf(out, "\n*** PAGE ***  %s\n\nType help to read this again, wait to let some time pass, or give up.\n", d.Page())

	lines := make(chan string)
	go func() {
		defer close(lines)
		for s := bufio.NewScanner(in); s.Scan(); {
			select {
			case lines <- s.Text():
			case <-d.Done():
				return
			}
		}
	}()
	for {
		fmt.Fprint(out, "\n> ")
		select {
		case <-d.Done():
			fmt.Fprintf(out, "\n\n%s\n", d.Story())
			return d.Result(), nil
		case line, ok := <-lines:
			if !ok {
				line = "give up"
			}
			answer, quit := d.command(line)
			if quit {
				d.Close()
				fmt.Fprintf(out, "%s\n", d.Story())
				return d.Result(), nil
			}
			fmt.Fprintln(out, answer)
		}
	}
}

func (d *Desk) command(line string) (answer string, quit bool) {
	verb, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
	rest = strings.TrimSpace(rest)
	switch verb {
	case "":
		return d.Status(), false
	case "help":
		return d.Page(), false
	case "status":
		return d.Status(), false
	case "show":
		return d.Show(rest), false
	case "logs":
		return d.Logs(rest), false
	case "do":
		name, with, _ := strings.Cut(rest, " ")
		return d.Act(name, with), false
	case "wait":
		n, err := strconv.ParseFloat(rest, 64)
		if err != nil {
			n = 2
		}
		return d.Wait(n), false
	case "give", "quit", "exit":
		return "", true
	}
	return "Commands: status, show, logs, do, wait, help, give up.", false
}

// Wait lets time pass, at most ten seconds, and ends early if the shift does.
func (d *Desk) Wait(seconds float64) string {
	select {
	case <-time.After(time.Duration(min(max(seconds, 0), 10) * float64(time.Second))):
	case <-d.Done():
	}
	return d.Status()
}
