package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/toolpin"
)

const toolsUsage = `usage: writ tools <command> [flags]

commands:
  list     list the server's tools, and which are held for review
  diff     show what is new or changed in the held tools (writ tools diff [name...])
  accept   show the same, then let agents use them (writ tools accept <name>... or -all)
  export   print the server's tools as a file for -tools-file or a toolsConfigMap

A gateway accepts the tools it finds at its first start. After that, tools the
server adds or changes are hidden from agents and refused until accepted.

`

func toolsCmd(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, toolsUsage)
		return errors.New("missing tools command")
	}
	switch args[0] {
	case "list":
		return toolsList(args[1:])
	case "diff":
		return toolsReview("diff", args[1:])
	case "accept":
		return toolsReview("accept", args[1:])
	case "export":
		return toolsExport(args[1:])
	default:
		fmt.Fprint(os.Stderr, toolsUsage)
		return fmt.Errorf("unknown tools command %q", args[0])
	}
}

func fetchTools(c *adminClient) ([]gateway.ToolInfo, error) {
	var out struct {
		Tools []gateway.ToolInfo `json:"tools"`
	}
	err := c.get(context.Background(), "/tools", nil, &out)
	return out.Tools, err
}

func toolsList(args []string) error {
	fs := flag.NewFlagSet("tools list", flag.ExitOnError)
	admin := adminFlags(fs, defaultAdminURL(), adminURLHelp)
	_ = fs.Parse(args)
	c, err := admin()
	if err != nil {
		return err
	}
	tools, err := fetchTools(c)
	if err != nil {
		return err
	}
	held := 0
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TOOL\tCLASS\tSTATUS")
	for _, t := range tools {
		if t.Status != gateway.ToolAccepted {
			held++
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", visible(t.Name), classChange(t), t.Status)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if held > 0 {
		fmt.Printf("\n%d held; see: writ tools diff\n", held)
	}
	return nil
}

func classChange(t gateway.ToolInfo) string {
	if t.AcceptedClass != "" && t.AcceptedClass != t.Class {
		return fmt.Sprintf("%s (was %s)", t.Class, t.AcceptedClass)
	}
	return string(t.Class)
}

// toolsReview is diff and accept: accepting shows the same, then asks.
func toolsReview(cmd string, args []string) error {
	fs := flag.NewFlagSet("tools "+cmd, flag.ExitOnError)
	admin := adminFlags(fs, defaultAdminURL(), adminURLHelp)
	var all, yes bool
	if cmd == "accept" {
		fs.BoolVar(&all, "all", false, "accept every held tool")
		fs.BoolVar(&yes, "yes", false, "don't ask")
	}
	// Names may come before or after the flags.
	var names []string
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		names, args = append(names, args[0]), args[1:]
	}
	_ = fs.Parse(args)
	names = append(names, fs.Args()...)
	if cmd == "accept" && (len(names) == 0) != all {
		return errors.New("usage: writ tools accept <name>... (or -all; see: writ tools list)")
	}

	c, err := admin()
	if err != nil {
		return err
	}
	tools, err := fetchTools(c)
	if err != nil {
		return err
	}
	for _, n := range names {
		i := slices.IndexFunc(tools, func(t gateway.ToolInfo) bool { return t.Name == n })
		if i < 0 {
			return fmt.Errorf("%s: %w", n, gateway.ErrNoSuchTool)
		}
		if tools[i].Status == gateway.ToolAccepted {
			return fmt.Errorf("%s: %w", n, gateway.ErrNotHeld)
		}
	}
	var review []gateway.ToolInfo
	for _, t := range tools {
		if t.Status == gateway.ToolAccepted || len(names) > 0 && !slices.Contains(names, t.Name) {
			continue
		}
		if err := printToolDiff(os.Stdout, t); err != nil {
			return err
		}
		if t.Status != gateway.ToolUnusable {
			review = append(review, t)
		} else if len(names) > 0 && cmd == "accept" {
			return fmt.Errorf("%s: %w", t.Name, gateway.ErrUnusable)
		}
	}
	if len(review) == 0 {
		fmt.Println("nothing to accept")
		return nil
	}
	if cmd == "diff" {
		return nil
	}
	if !yes {
		fmt.Printf("Let agents use %d tool(s) as shown? [y/N] ", len(review))
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Println()
			return errors.New("nothing accepted")
		}
	}
	for _, t := range review {
		body := map[string]string{"digest": t.Digest, "by": os.Getenv("USER")}
		if err := c.post(context.Background(), "/tools/"+url.PathEscape(t.Name)+"/accept", body, &t); err != nil {
			return fmt.Errorf("%s: %w", t.Name, err)
		}
		fmt.Printf("accepted %s (%s)\n", visible(t.Name), t.Class)
	}
	return nil
}

// printToolDiff shows the parts of a definition that differ from the accepted
// one, or all of a new one.
func printToolDiff(w io.Writer, t gateway.ToolInfo) error {
	fmt.Fprintf(w, "%s: %s, %s\n", visible(t.Name), t.Status, classChange(t))
	if t.Problem != "" {
		fmt.Fprintf(w, "  %s\n", visible(t.Problem))
	}
	var was, now map[string]json.RawMessage
	if err := json.Unmarshal(t.Definition, &now); err != nil {
		return err
	}
	if len(t.Accepted) > 0 {
		if err := json.Unmarshal(t.Accepted, &was); err != nil {
			return err
		}
	}
	keys := maps.Clone(now)
	maps.Copy(keys, was)
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		a, b := readable(was[k]), readable(now[k])
		if a == b || k == "name" {
			continue
		}
		if a != "" {
			fmt.Fprintf(w, "  - %s: %s\n", k, a)
		}
		if b != "" {
			fmt.Fprintf(w, "  + %s: %s\n", k, b)
		}
	}
	fmt.Fprintln(w)
	return nil
}

// readable is a JSON value on one line, with invisible characters escaped:
// that's where instructions to agents hide from the people who review them.
func readable(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return visible(string(raw))
	}
	if s, ok := v.(string); ok {
		return strconv.Quote(s)
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return visible(string(raw))
	}
	return visible(strings.TrimSpace(b.String()))
}

// visible escapes what a terminal wouldn't show, or would act on.
func visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strconv.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		q := strconv.QuoteRune(r)
		b.WriteString(q[1 : len(q)-1])
	}
	return b.String()
}

func toolsExport(args []string) error {
	fs := flag.NewFlagSet("tools export", flag.ExitOnError)
	admin := adminFlags(fs, defaultAdminURL(), adminURLHelp)
	_ = fs.Parse(args)
	c, err := admin()
	if err != nil {
		return err
	}
	tools, err := fetchTools(c)
	if err != nil {
		return err
	}
	out, held := toolpin.Accepted{}, 0
	for _, t := range tools {
		if t.Status != gateway.ToolAccepted {
			held++
		}
		out[t.Name] = toolpin.Entry{Definition: t.Definition} // version control has who and when
	}
	b, err := toolpin.Encode(out)
	if err != nil {
		return err
	}
	if held > 0 {
		fmt.Fprintf(os.Stderr, "includes %d tool(s) nobody has accepted yet; review the file before you use it (writ tools diff)\n", held)
	}
	_, err = os.Stdout.Write(b)
	return err
}
