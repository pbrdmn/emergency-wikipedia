package cli

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/pbrdmn/emergency-wikipedia/internal/config"
	"github.com/pbrdmn/emergency-wikipedia/internal/ingest"
	"github.com/pbrdmn/emergency-wikipedia/internal/jobs"
	"github.com/pbrdmn/emergency-wikipedia/internal/library"
	"github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/presets"
	"github.com/pbrdmn/emergency-wikipedia/internal/progress"
	"github.com/pbrdmn/emergency-wikipedia/internal/store"
	"github.com/pbrdmn/emergency-wikipedia/internal/tui"
	"github.com/pbrdmn/emergency-wikipedia/internal/version"
	"github.com/pbrdmn/emergency-wikipedia/internal/web"
	"github.com/pbrdmn/emergency-wikipedia/internal/zim"
)

type app struct {
	cfg config.Config
	st  *store.Store
	lib *library.Library
}

func Execute() error {
	root := newRoot()
	return root.Execute()
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "wiki",
		Short: "Offline Wikipedia for emergencies",
		Long: `wiki builds, searches, reads and serves a local-first offline edition of English Wikipedia.

Common workflows:
  wiki download --top 1000          Fast starter edition
  wiki download --preset emergency  Curated emergency pack
  wiki download --top 10000         Default full edition
  wiki update                       Refresh changed articles only
  wiki fetch "black hole"           Add one article on demand
  wiki enrich                       Add lead images to existing articles
  wiki                              Open the terminal reader
  wiki serve                        Open the web reader
  wiki zim download top100          Download a Kiwix pack
  wiki zim import file.zim          Import a downloaded pack

For all download options:
  wiki download --help

Running "wiki" with no arguments opens the terminal UI when stdout is a TTY.`,
		Example: `  wiki download --top 1000
  wiki download --top 10000 --months 60
  wiki fetch "black hole"
  wiki serve
  wiki tui`,
		Version:       version.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !term.IsTerminal(int(os.Stdout.Fd())) {
				return cmd.Help()
			}
			return runTUI(cmd)
		},
	}
	root.PersistentFlags().String("db", "", "path to the library database")

	root.SetVersionTemplate(`{{.Name}} {{.Version}}
`)
	root.AddCommand(
		newDownloadCmd(),
		newUpdateCmd(),
		newFetchCmd(),
		newEnrichCmd(),
		newReindexCmd(),
		newSearchCmd(),
		newSavedCmd(),
		newShowCmd(),
		newCopyCmd(),
		newExportCmd(),
		newPrintCmd(),
		newBookmarkCmd(),
		newFolderCmd(),
		newHistoryCmd(),
		newRandomCmd(),
		newServeCmd(),
		newTUICmd(),
		newStatsCmd(),
		newDoctorCmd(),
		newBackupCmd(),
		newRestoreCmd(),
		newPackCmd(),
		newUnpackCmd(),
		newEditionsCmd(),
		newPruneCmd(),
		newVacuumCmd(),
		newZimCmd(),
	)
	return root
}

func (a *app) close() {
	if a.st != nil {
		_ = a.st.Close()
	}
}

func load(cmd *cobra.Command) (*app, error) {
	cfg, err := config.Default()
	if err != nil {
		return nil, err
	}
	if db, _ := cmd.Flags().GetString("db"); db != "" {
		cfg.DBPath = db
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	a := &app{cfg: cfg, st: st, lib: library.New(st, cfg.Lang)}
	return a, nil
}

func newDownloadCmd() *cobra.Command {
	var top, months, jobs int
	var edition string
	var refresh bool
	var progressMode, media, preset string
	cmd := &cobra.Command{
		Use:   "download",
		Short: "Build an offline edition from Wikimedia pageview rankings",
		Long: `Build an offline edition from Wikimedia pageview rankings.

The download runs in four phases:
  1. Fetch monthly pageview rankings.
  2. Resolve titles and redirects.
  3. Fetch and normalize article HTML.
  4. Build internal links and the search index.

Articles already in the library are skipped unless --refresh is used, so
interrupted downloads can be resumed by running the same command again.

A 10,000-article text-only edition usually takes 30-60 minutes and about
1-3 GB of disk space, depending on network speed and API throttling.`,
		Example: `  wiki download --top 1000
  wiki download --top 10000 --months 60
  wiki download --top 10000 --jobs 6
  wiki download --top 10000 --refresh
  wiki download --top 10000 --edition full`,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if top <= 0 {
				return fmt.Errorf("--top must be positive")
			}
			pp := progress.New(progressMode)
			var titles []string
			if preset != "" {
				var ok bool
				titles, ok = presets.Get(preset)
				if !ok {
					return fmt.Errorf("unknown preset %q (choose emergency, medical or survival)", preset)
				}
				pp.Line("Building edition %q from the %s preset (%d curated articles).", edition, preset, len(titles))
			} else {
				pp.Line("Building edition %q with up to %d articles (%d months of pageviews).", edition, top, months)
			}
			pp.Line("This is resumable; press Ctrl+C and rerun the same command if needed.")
			ing := ingest.New(a.st, a.cfg.UserAgent, a.cfg.Lang)
			ed, err := ing.Download(ctx, ingest.Options{Top: top, Months: months, Jobs: jobs, Edition: edition, Lang: a.cfg.Lang, UserAgent: a.cfg.UserAgent, Refresh: refresh, Media: media, Titles: titles, Progress: pp.Update})
			pp.Finish()
			if err != nil {
				return err
			}
			fmt.Printf("Edition %q is ready: %d articles, %d links.\n", ed.Name, ed.ArticleCount, statsLinks(ctx, a))
			fmt.Printf("Try: wiki tui   or   wiki serve\n")
			return nil
		},
	}
	cmd.Flags().IntVar(&top, "top", 10000, "number of ranked articles to keep (use 1000 for a quick start)")
	cmd.Flags().IntVar(&months, "months", 60, "months of pageview history used for ranking")
	cmd.Flags().IntVar(&jobs, "jobs", 4, "concurrent Wikipedia requests, 2-6 recommended")
	cmd.Flags().StringVar(&edition, "edition", "default", "edition name; use separate names for separate libraries")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "re-fetch already-cached articles instead of skipping them")
	cmd.Flags().StringVar(&progressMode, "progress", "auto", "progress style: auto, plain or none")
	cmd.Flags().StringVar(&media, "media", "lead", "media policy: lead or none")
	cmd.Flags().StringVar(&preset, "preset", "", "curated preset: emergency, medical or survival")
	return cmd
}

func newUpdateCmd() *cobra.Command {
	var top, months, jobs int
	var progressMode, media string
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Incrementally refresh the current edition",
		Long: `Refresh pageview rankings and fetch only articles whose revisions changed.
Existing bookmarks, history and unchanged articles are preserved.`,
		Example: `  wiki update
  wiki update --top 10000 --months 60
  wiki update --jobs 6`,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			pp := progress.New(progressMode)
			pp.Line("Updating the latest edition (top %d, %d months of pageviews).", top, months)
			ing := ingest.New(a.st, a.cfg.UserAgent, a.cfg.Lang)
			ed, err := ing.Update(ctx, ingest.Options{Top: top, Months: months, Jobs: jobs, Lang: a.cfg.Lang, UserAgent: a.cfg.UserAgent, Media: media, Progress: pp.Update})
			pp.Finish()
			if err != nil {
				return err
			}
			fmt.Printf("Edition %q updated: %d articles, %d links.\n", ed.Name, ed.ArticleCount, statsLinks(ctx, a))
			return nil
		},
	}
	cmd.Flags().IntVar(&top, "top", 10000, "number of ranked articles to keep")
	cmd.Flags().IntVar(&months, "months", 60, "months of pageview history used for ranking")
	cmd.Flags().IntVar(&jobs, "jobs", 4, "concurrent Wikipedia requests")
	cmd.Flags().StringVar(&progressMode, "progress", "auto", "progress style: auto, plain or none")
	cmd.Flags().StringVar(&media, "media", "lead", "media policy: lead or none")
	return cmd
}

func newFetchCmd() *cobra.Command {
	var first, all, refresh, offline, noShow bool
	var limit int
	cmd := &cobra.Command{
		Use:   "fetch \"term\"",
		Short: "Search Wikipedia online and cache an article locally",
		Long: `Search English Wikipedia online, cache the result list, and add the selected
article to the offline library. Repeating the same search works offline from
the cached result list.`,
		Example: `  wiki fetch "black hole"
  wiki fetch "black hole" --first --no-show
  wiki fetch "anberlin" --all
  wiki fetch "black hole" --offline
  wiki fetch "black hole" --refresh`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if first && all {
				return fmt.Errorf("--first and --all cannot be used together")
			}
			termText := strings.TrimSpace(args[0])
			if !refresh && !all {
				if v, err := a.lib.ViewByTitle(ctx, termText); err == nil {
					if noShow {
						fmt.Printf("Already cached: %s\n", v.Article.Title)
						return nil
					}
					return showView(a.lib, v, "text")
				}
			}
			ing := ingest.New(a.st, a.cfg.UserAgent, a.cfg.Lang)
			results, err := ing.SearchRemote(ctx, termText, limit, refresh, offline)
			if err != nil {
				return err
			}
			if len(results) == 0 {
				return fmt.Errorf("no Wikipedia results for %q", termText)
			}
			choice := 0
			if !first && !all && term.IsTerminal(int(os.Stdin.Fd())) && len(results) > 1 {
				fmt.Printf("Matches for %q:\n", termText)
				for i, r := range results {
					fmt.Printf("  %2d. %s\n", i+1, r.Title)
				}
				fmt.Printf("Choose 1-%d, or 0 for all [1]: ", len(results))
				line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
				choice, all = parseFetchSelection(line, len(results))
			}
			targets := results[choice : choice+1]
			if all {
				targets = results
			}

			pp := progress.New("auto")
			fetched := 0
			skipped := 0
			failed := 0
			var cached []model.Article
			for i, target := range targets {
				if !refresh {
					if _, err := a.lib.ViewByTitle(ctx, target.Title); err == nil {
						skipped++
						pp.Update("fetching", i+1, len(targets), target.Title+" (already cached)")
						continue
					}
				}
				a2, err := ing.FetchTitle(ctx, target.Title, 0)
				if err != nil {
					failed++
					pp.Line("Failed %s: %v", target.Title, err)
					pp.Update("fetching", i+1, len(targets), target.Title)
					continue
				}
				fetched++
				cached = append(cached, a2)
				pp.Update("fetching", i+1, len(targets), target.Title)
			}
			pp.Finish()
			if all || len(targets) > 1 {
				fmt.Printf("Cached %d of %d articles", fetched, len(targets))
				if skipped > 0 {
					fmt.Printf(" (%d already cached)", skipped)
				}
				if failed > 0 {
					fmt.Printf(" — %d failed", failed)
				}
				fmt.Println()
			} else if fetched == 1 {
				fmt.Fprintf(os.Stderr, "Cached %q (%d words).\n", cached[0].Title, cached[0].WordCount)
			}
			if noShow {
				return nil
			}
			var show model.Article
			if len(cached) > 0 {
				show = cached[0]
			} else if skipped > 0 {
				if v, err := a.lib.ViewByTitle(ctx, targets[0].Title); err == nil {
					show = v.Article
				}
			}
			if show.Slug == "" {
				if failed > 0 {
					return fmt.Errorf("no articles were cached")
				}
				return nil
			}
			v, err := a.lib.ViewBySlug(ctx, show.Slug)
			if err != nil {
				return err
			}
			_ = a.lib.RecordView(ctx, v.Article.ID)
			return showView(a.lib, v, "text")
		},
	}
	cmd.Flags().BoolVar(&first, "first", false, "cache the top result without prompting")
	cmd.Flags().BoolVar(&all, "all", false, "cache all displayed search results")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "ignore cached search results")
	cmd.Flags().BoolVar(&offline, "offline", false, "use only cached search results")
	cmd.Flags().BoolVar(&noShow, "no-show", false, "cache without printing the article")
	cmd.Flags().IntVar(&limit, "limit", 10, "number of remote search results")
	return cmd
}

func parseFetchSelection(input string, n int) (choice int, all bool) {
	input = strings.TrimSpace(input)
	if input == "" {
		return 0, false
	}
	v, err := strconv.Atoi(input)
	if err != nil || v < 0 || v > n {
		return 0, false
	}
	if v == 0 {
		return 0, true
	}
	return v - 1, false
}

func newEnrichCmd() *cobra.Command {
	var limit int
	var editionName, progressMode string
	cmd := &cobra.Command{
		Use:   "enrich",
		Short: "Add lead images to an existing offline edition",
		Long: `Fetch lead images for existing articles without re-downloading article HTML.
This is useful for libraries built before image support was enabled.`,
		Example: `  wiki enrich
  wiki enrich --limit 100
  wiki enrich --edition default`,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			ed, err := a.st.EditionByName(ctx, editionName)
			if err != nil {
				return fmt.Errorf("edition %q not found", editionName)
			}
			pp := progress.New(progressMode)
			ing := ingest.New(a.st, a.cfg.UserAgent, a.cfg.Lang)
			stored, attempted, err := ing.EnrichImages(ctx, ed.ID, limit, func(done, total int, title string) {
				pp.Update("images", done, total, title)
			})
			pp.Finish()
			if err != nil {
				return err
			}
			fmt.Printf("Stored %d lead images (%d articles had an image).\n", stored, attempted)
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 0, "maximum articles to enrich")
	cmd.Flags().StringVar(&editionName, "edition", "default", "edition name")
	cmd.Flags().StringVar(&progressMode, "progress", "auto", "progress style: auto, plain or none")
	return cmd
}

func newReindexCmd() *cobra.Command {
	var editionName, progressMode string
	cmd := &cobra.Command{
		Use:   "reindex",
		Short: "Rebuild searchable prose and the full-text index",
		Long: `Rebuild article search text from stored cleaned HTML.

Use this after upgrading from a version that indexed table and infobox cells in
the search body. It does not download anything and preserves bookmarks/history.`,
		Example: `  wiki reindex
  wiki reindex --edition default`,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			ed, err := a.st.EditionByName(ctx, editionName)
			if err != nil {
				return fmt.Errorf("edition %q not found", editionName)
			}
			pp := progress.New(progressMode)
			n, err := a.st.Reindex(ctx, ed.ID, func(done, total int) {
				pp.Update("reindex", done, total, "")
			})
			pp.Finish()
			if err != nil {
				return err
			}
			_ = a.st.Optimize(ctx)
			fmt.Printf("Reindexed %d articles in edition %q.\n", n, ed.Name)
			return nil
		},
	}
	cmd.Flags().StringVar(&editionName, "edition", "default", "edition name")
	cmd.Flags().StringVar(&progressMode, "progress", "auto", "progress style: auto, plain or none")
	return cmd
}

func newSearchCmd() *cobra.Command {
	var limit int
	var asJSON bool
	var offset int
	cmd := &cobra.Command{
		Use:   "search QUERY",
		Short: "Search the local offline library",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			q := strings.Join(args, " ")
			res, err := a.lib.Search(context.Background(), q, limit, offset)
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}
			if len(res) == 0 {
				fmt.Printf("No local results for %q.\nTry: wiki fetch %q\n", q, q)
				return nil
			}
			for i, r := range res {
				snip := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(r.Snippet, "\x01", ""), "\x02", ""))
				fmt.Printf("%2d. %s\n    %s\n    /wiki/%s\n", i+1+offset, r.Title, snip, r.Slug)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum results")
	cmd.Flags().IntVar(&offset, "offset", 0, "result offset")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

func newSavedCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "saved", Short: "Manage saved searches"}
	add := &cobra.Command{
		Use:   "add QUERY",
		Short: "Save a search",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			return a.st.SaveSearch(context.Background(), strings.Join(args, " "))
		},
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List saved searches",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			terms, err := a.st.SavedSearches(context.Background())
			if err != nil {
				return err
			}
			for _, t := range terms {
				fmt.Println(t)
			}
			return nil
		},
	}
	remove := &cobra.Command{
		Use:   "remove QUERY",
		Short: "Remove a saved search",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			return a.st.RemoveSavedSearch(context.Background(), strings.Join(args, " "))
		},
	}
	cmd.AddCommand(add, list, remove)
	return cmd
}

func newShowCmd() *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "show TITLE",
		Short: "Print an article from the offline library",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			title := strings.Join(args, " ")
			v, err := a.lib.ViewByTitle(context.Background(), title)
			if err != nil {
				if v, err = a.lib.ViewBySlug(context.Background(), title); err != nil {
					return fmt.Errorf("article %q not found; try `wiki search` or `wiki fetch`", title)
				}
			}
			if format == "text" || format == "txt" || format == "" {
				_ = a.lib.RecordView(context.Background(), v.Article.ID)
			}
			return showView(a.lib, v, format)
		},
	}
	cmd.Flags().StringVar(&format, "format", "text", "text, markdown or html")
	return cmd
}

func newCopyCmd() *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "copy TITLE",
		Short: "Copy an article to stdout",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			title := strings.Join(args, " ")
			v, err := a.lib.ViewByTitle(context.Background(), title)
			if err != nil {
				if v, err = a.lib.ViewBySlug(context.Background(), title); err != nil {
					return err
				}
			}
			switch strings.ToLower(format) {
			case "url":
				fmt.Printf("https://en.wikipedia.org/wiki/%s\n", strings.ReplaceAll(v.Article.Title, " ", "_"))
			case "md", "markdown":
				md, err := a.lib.Markdown(context.Background(), v.Article.ID)
				if err != nil {
					return err
				}
				fmt.Print(md)
			case "html":
				fmt.Print(v.Article.HTML)
			default:
				fmt.Print(v.Article.Text)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&format, "format", "text", "text, md, html or url")
	return cmd
}

func newExportCmd() *cobra.Command {
	var format, out, folder, collection string
	cmd := &cobra.Command{
		Use:   "export [TITLE]",
		Short: "Export an article or bookmark folder as HTML, Markdown or text",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			if folder == "" {
				folder = collection // deprecated alias
			}
			var data []byte
			var ext string
			if folder != "" {
				data, ext, err = a.lib.ExportFolder(context.Background(), folder, format)
			} else {
				if len(args) == 0 {
					return fmt.Errorf("provide an article title or --folder")
				}
				data, ext, err = a.lib.ExportTitle(context.Background(), strings.Join(args, " "), format)
			}
			if err != nil {
				return err
			}
			if out == "" || out == "-" {
				_, err = os.Stdout.Write(data)
				return err
			}
			if !strings.Contains(filepath.Base(out), ".") {
				out += "." + ext
			}
			if err := os.WriteFile(out, data, 0o644); err != nil {
				return err
			}
			fmt.Printf("Wrote %s\n", out)
			return nil
		},
	}
	cmd.Flags().StringVar(&format, "format", "md", "html, md, txt or epub")
	cmd.Flags().StringVarP(&out, "out", "o", "", "output path (default stdout)")
	cmd.Flags().StringVar(&folder, "folder", "", "export a bookmark folder path")
	cmd.Flags().StringVar(&collection, "collection", "", "deprecated alias for --folder")
	return cmd
}

func resolveFolder(st *store.Store, path string) (int64, error) {
	ids, err := st.FolderIDsForPath(context.Background(), path)
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, fmt.Errorf("folder %q does not exist", path)
	}
	return ids[0], nil
}

func newFolderCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "folder", Short: "Manage hierarchical bookmark folders"}
	create := &cobra.Command{
		Use:   "create PATH",
		Short: "Create a folder path such as \"Emergency medicine/CPR\"",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			if _, err := a.st.EnsureFolderPath(context.Background(), args[0]); err != nil {
				return err
			}
			fmt.Printf("Created folder %s\n", args[0])
			return nil
		},
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List bookmark folders",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			folders, err := a.st.BookmarkFolders(context.Background())
			if err != nil {
				return err
			}
			for _, f := range folders {
				path, _ := a.st.FolderPath(context.Background(), f.ID)
				entries, _ := a.st.FolderEntries(context.Background(), f.ID, false)
				fmt.Printf("%s (%d bookmarks)\n", path, len(entries))
			}
			return nil
		},
	}
	show := &cobra.Command{
		Use:   "show PATH",
		Short: "Show bookmarks in a folder and its subfolders",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			id, err := resolveFolder(a.st, args[0])
			if err != nil {
				return err
			}
			items, err := a.st.FolderEntries(context.Background(), id, true)
			if err != nil {
				return err
			}
			for _, b := range items {
				path, _ := a.st.FolderPath(context.Background(), b.FolderID)
				fmt.Printf("%s  [%s]  /wiki/%s\n", b.Title, path, b.Slug)
			}
			return nil
		},
	}
	rename := &cobra.Command{
		Use:   "rename PATH NEW_NAME",
		Short: "Rename a folder",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			id, err := resolveFolder(a.st, args[0])
			if err != nil {
				return err
			}
			return a.st.RenameFolder(context.Background(), id, args[1])
		},
	}
	move := &cobra.Command{
		Use:   "move PATH [NEW_PARENT]",
		Short: "Move a folder under a new parent (omit for root)",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			id, err := resolveFolder(a.st, args[0])
			if err != nil {
				return err
			}
			parent := int64(0)
			if len(args) == 2 && strings.TrimSpace(args[1]) != "" {
				parent, err = resolveFolder(a.st, args[1])
				if err != nil {
					return err
				}
			}
			return a.st.MoveFolder(context.Background(), id, parent)
		},
	}
	var recursive bool
	remove := &cobra.Command{
		Use:   "remove PATH",
		Short: "Remove a folder",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			id, err := resolveFolder(a.st, args[0])
			if err != nil {
				return err
			}
			return a.st.DeleteFolder(context.Background(), id, recursive)
		},
	}
	remove.Flags().BoolVar(&recursive, "recursive", false, "delete subfolders and bookmarks too")
	cmd.AddCommand(create, list, show, rename, move, remove)
	return cmd
}

func newPrintCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "print TITLE",
		Short: "Open a print-ready article in the browser",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			title := strings.Join(args, " ")
			data, _, err := a.lib.ExportTitle(context.Background(), title, "print")
			if err != nil {
				return err
			}
			if out == "" {
				f, err := os.CreateTemp(a.cfg.DataDir, "print-*.html")
				if err != nil {
					return err
				}
				out = f.Name()
				f.Close()
			}
			if err := os.WriteFile(out, data, 0o644); err != nil {
				return err
			}
			if err := openBrowser(out); err != nil {
				return fmt.Errorf("wrote %s; could not open browser: %w", out, err)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&out, "out", "o", "", "write HTML to this path instead of a temp file")
	return cmd
}

func newBookmarkCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "bookmark", Short: "Manage hierarchical bookmarks"}
	var folder, note string
	add := &cobra.Command{
		Use:   "add TITLE",
		Short: "Bookmark an article in a folder path",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			v, err := a.lib.ViewByTitle(context.Background(), strings.Join(args, " "))
			if err != nil {
				return err
			}
			folderID, err := a.st.EnsureFolderPath(context.Background(), folder)
			if err != nil {
				return err
			}
			if _, err := a.st.AddBookmarkEntry(context.Background(), v.Article.ID, folderID, note); err != nil {
				return err
			}
			fmt.Printf("Bookmarked %s", v.Article.Title)
			if folder != "" {
				fmt.Printf(" in %s", folder)
			}
			fmt.Println()
			return nil
		},
	}
	var removeFolder string
	remove := &cobra.Command{
		Use:   "remove TITLE",
		Short: "Remove a bookmark (all placements unless --folder is given)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			v, err := a.lib.ViewByTitle(context.Background(), strings.Join(args, " "))
			if err != nil {
				return err
			}
			if removeFolder == "" {
				if err := a.st.RemoveBookmark(context.Background(), v.Article.ID); err != nil {
					return err
				}
			} else {
				bm, err := a.st.Bookmarks(context.Background())
				if err != nil {
					return err
				}
				removed := false
				for _, b := range bm {
					if b.ID == v.Article.ID && strings.EqualFold(b.Folder, strings.Trim(removeFolder, "/ ")) {
						if err := a.st.RemoveBookmarkEntry(context.Background(), b.EntryID); err != nil {
							return err
						}
						removed = true
					}
				}
				if !removed {
					return fmt.Errorf("no bookmark for %q in folder %q", v.Article.Title, removeFolder)
				}
			}
			fmt.Printf("Removed bookmark for %s\n", v.Article.Title)
			return nil
		},
	}
	var tree bool
	list := &cobra.Command{
		Use:   "list",
		Short: "List bookmarks",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			bm, err := a.lib.Bookmarks(context.Background())
			if err != nil {
				return err
			}
			last := "\x00"
			for _, b := range bm {
				path := b.Folder
				if path == "" {
					path = "(root)"
				}
				if tree {
					if b.Folder != last {
						fmt.Printf("%s\n", path)
						last = b.Folder
					}
					extra := ""
					if b.Note != "" {
						extra = " — " + b.Note
					}
					fmt.Printf("  %s%s  /wiki/%s\n", b.Title, extra, b.Slug)
					continue
				}
				extra := ""
				if b.Note != "" {
					extra = " — " + b.Note
				}
				fmt.Printf("%s  [%s]  /wiki/%s%s\n", b.Title, path, b.Slug, extra)
			}
			return nil
		},
	}
	var moveFrom, moveTo string
	move := &cobra.Command{
		Use:   "move TITLE --folder TARGET",
		Short: "Move a bookmark to another folder",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			if moveTo == "" {
				return fmt.Errorf("provide --folder TARGET")
			}
			v, err := a.lib.ViewByTitle(context.Background(), strings.Join(args, " "))
			if err != nil {
				return err
			}
			target, err := a.st.EnsureFolderPath(context.Background(), moveTo)
			if err != nil {
				return err
			}
			bm, err := a.st.Bookmarks(context.Background())
			if err != nil {
				return err
			}
			moved := 0
			for _, b := range bm {
				if b.ID != v.Article.ID {
					continue
				}
				if moveFrom != "" && !strings.EqualFold(b.Folder, strings.Trim(moveFrom, "/ ")) {
					continue
				}
				if err := a.st.MoveBookmarkEntry(context.Background(), b.EntryID, target); err != nil {
					return err
				}
				moved++
				if moveFrom != "" {
					break
				}
			}
			if moved == 0 {
				return fmt.Errorf("no matching bookmark for %q", v.Article.Title)
			}
			fmt.Printf("Moved %s to %s\n", v.Article.Title, moveTo)
			return nil
		},
	}
	add.Flags().StringVar(&folder, "folder", "", "bookmark folder path, e.g. \"Emergency medicine/CPR\"")
	add.Flags().StringVar(&note, "note", "", "bookmark note")
	list.Flags().BoolVar(&tree, "tree", false, "group bookmarks by folder path")
	remove.Flags().StringVar(&removeFolder, "folder", "", "only remove the placement in this folder")
	move.Flags().StringVar(&moveTo, "folder", "", "target folder path")
	move.Flags().StringVar(&moveFrom, "from", "", "source folder path (default: all placements)")
	cmd.AddCommand(add, remove, list, move)
	return cmd
}

func newHistoryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "history",
		Short: "List recently read articles",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			h, err := a.lib.History(context.Background(), 50)
			if err != nil {
				return err
			}
			for _, e := range h {
				fmt.Printf("%s  %s  /wiki/%s\n", e.LastViewedAt, e.Title, e.Slug)
			}
			return nil
		},
	}
	return cmd
}

func newRandomCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "random",
		Short: "Print a random article",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			v, err := a.lib.Random(context.Background())
			if err != nil {
				return err
			}
			_ = a.lib.RecordView(context.Background(), v.Article.ID)
			return showView(a.lib, v, "text")
		},
	}
}

func newServeCmd() *cobra.Command {
	var addr, token string
	var open, logRequests, resumeJobs bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the web interface",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if open {
				go func() {
					time.Sleep(400 * time.Millisecond)
					_ = openBrowser("http://" + addr + "/")
				}()
			}
			fmt.Fprintf(os.Stderr, "Emergency Wikipedia is available at http://%s/\n", addr)
			ing := ingest.New(a.st, a.cfg.UserAgent, a.cfg.Lang)
			fetcher := func(ctx context.Context, title string) (model.Article, error) {
				return ing.FetchTitle(ctx, title, 0)
			}
			mgr := jobs.New(a.st, func(ctx context.Context, title string) (model.Article, error) {
				return ing.FetchTitleNoResolve(ctx, title, 0)
			}, log.Default())
			if token == "" {
				token = os.Getenv("WIKI_TOKEN")
			}
			if resumeJobs {
				if n := mgr.ResumeInterrupted(ctx); n > 0 {
					log.Printf("resumed %d interrupted jobs", n)
				}
			}
			return web.Run(ctx, a.lib, fetcher, mgr, addr, token, logRequests)
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:8080", "listen address")
	cmd.Flags().BoolVar(&open, "open", true, "open the browser")
	cmd.Flags().BoolVar(&logRequests, "log-requests", false, "log every HTTP request")
	cmd.Flags().StringVar(&token, "token", "", "require this token for non-static web access (or set WIKI_TOKEN)")
	cmd.Flags().BoolVar(&resumeJobs, "resume-jobs", false, "resume interrupted fetch jobs on startup")
	return cmd
}

func newTUICmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Browse the library in the terminal",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTUI(cmd)
		},
	}
}

func runTUI(cmd *cobra.Command) error {
	a, err := load(cmd)
	if err != nil {
		return err
	}
	defer a.close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ing := ingest.New(a.st, a.cfg.UserAgent, a.cfg.Lang)
	fetcher := func(ctx context.Context, title string) (model.Article, error) {
		return ing.FetchTitle(ctx, title, 0)
	}
	mgr := jobs.New(a.st, func(ctx context.Context, title string) (model.Article, error) {
		return ing.FetchTitleNoResolve(ctx, title, 0)
	}, log.Default())
	return tui.Run(ctx, a.lib, fetcher, mgr)
}

func newBackupCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Write a consistent copy of the library database",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			if out == "" {
				out = a.cfg.DBPath + ".backup"
			}
			if err := a.st.Backup(context.Background(), out); err != nil {
				return err
			}
			fmt.Printf("Backup written to %s\n", out)
			return nil
		},
	}
	cmd.Flags().StringVarP(&out, "out", "o", "", "output path")
	return cmd
}

func newRestoreCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "restore FILE",
		Short: "Restore a database backup",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Default()
			if err != nil {
				return err
			}
			if db, _ := cmd.Flags().GetString("db"); db != "" {
				cfg.DBPath = db
			}
			if !force {
				if _, err := os.Stat(cfg.DBPath); err == nil {
					return fmt.Errorf("database already exists; use --force")
				}
			}
			if err := copyFile(args[0], cfg.DBPath); err != nil {
				return err
			}
			_ = os.Remove(cfg.DBPath + "-wal")
			_ = os.Remove(cfg.DBPath + "-shm")
			fmt.Printf("Restored database to %s\n", cfg.DBPath)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "overwrite an existing database")
	return cmd
}

func newPackCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "pack",
		Short: "Create a portable .zip archive of the library",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			if out == "" {
				out = "emergency-wikipedia.zip"
			}
			tmp, err := os.CreateTemp("", "wiki-pack-*.db")
			if err != nil {
				return err
			}
			tmpPath := tmp.Name()
			tmp.Close()
			_ = os.Remove(tmpPath)
			defer os.Remove(tmpPath)
			if err := a.st.Backup(context.Background(), tmpPath); err != nil {
				return err
			}
			f, err := os.Create(out)
			if err != nil {
				return err
			}
			defer f.Close()
			zw := zip.NewWriter(f)
			w, err := zw.Create("library.db")
			if err != nil {
				return err
			}
			sf, err := os.Open(tmpPath)
			if err != nil {
				return err
			}
			if _, err := io.Copy(w, sf); err != nil {
				sf.Close()
				return err
			}
			sf.Close()
			mw, _ := zw.Create("MANIFEST.json")
			fmt.Fprintf(mw, "{\n  \"format\": \"emergency-wikipedia\",\n  \"version\": %q,\n  \"created_at\": %q\n}\n", version.Version, time.Now().UTC().Format(time.RFC3339))
			if err := zw.Close(); err != nil {
				return err
			}
			fmt.Printf("Packed library to %s\n", out)
			return nil
		},
	}
	cmd.Flags().StringVarP(&out, "out", "o", "", "output zip path")
	return cmd
}

func newUnpackCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "unpack FILE.zip",
		Short: "Restore a portable library archive",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Default()
			if err != nil {
				return err
			}
			if db, _ := cmd.Flags().GetString("db"); db != "" {
				cfg.DBPath = db
			}
			if !force {
				if _, err := os.Stat(cfg.DBPath); err == nil {
					return fmt.Errorf("database already exists; use --force")
				}
			}
			zr, err := zip.OpenReader(args[0])
			if err != nil {
				return err
			}
			defer zr.Close()
			for _, zf := range zr.File {
				if filepath.Base(zf.Name) != "library.db" {
					continue
				}
				rc, err := zf.Open()
				if err != nil {
					return err
				}
				defer rc.Close()
				if err := os.MkdirAll(filepath.Dir(cfg.DBPath), 0o755); err != nil {
					return err
				}
				out, err := os.Create(cfg.DBPath)
				if err != nil {
					return err
				}
				if _, err := io.Copy(out, rc); err != nil {
					out.Close()
					return err
				}
				out.Close()
				_ = os.Remove(cfg.DBPath + "-wal")
				_ = os.Remove(cfg.DBPath + "-shm")
				fmt.Printf("Unpacked library to %s\n", cfg.DBPath)
				return nil
			}
			return fmt.Errorf("archive does not contain library.db")
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "overwrite an existing database")
	return cmd
}

func newEditionsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "editions", Short: "Manage library editions"}
	list := &cobra.Command{
		Use:   "list",
		Short: "List editions",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			eds, err := a.st.ListEditions(context.Background())
			if err != nil {
				return err
			}
			active, _ := a.st.ActiveEdition(context.Background())
			for _, e := range eds {
				mark := " "
				if e.ID == active.ID {
					mark = "*"
				}
				fmt.Printf("%s %-20s %-8s %-10s %6d articles  %s\n", mark, e.Name, e.Source, e.Status, e.ArticleCount, e.Language)
			}
			return nil
		},
	}
	use := &cobra.Command{
		Use:   "use NAME",
		Short: "Make an edition active",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			if err := a.st.SetActiveEdition(context.Background(), args[0]); err != nil {
				return err
			}
			fmt.Printf("Active edition: %s\n", args[0])
			return nil
		},
	}
	remove := &cobra.Command{
		Use:   "remove NAME",
		Short: "Delete an edition and all of its articles",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			if err := a.st.DeleteEdition(context.Background(), args[0]); err != nil {
				return err
			}
			fmt.Printf("Removed edition %s\n", args[0])
			return nil
		},
	}
	cmd.AddCommand(list, use, remove)
	return cmd
}

func newPruneCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "prune",
		Short: "Delete inactive articles and compact the database",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			n, err := a.st.DeleteInactiveArticles(context.Background())
			if err != nil {
				return err
			}
			if err := a.st.Vacuum(context.Background()); err != nil {
				return err
			}
			fmt.Printf("Pruned %d inactive articles and vacuumed the database.\n", n)
			return nil
		},
	}
}

func newVacuumCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "vacuum",
		Short: "Compact the SQLite database",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			if err := a.st.Vacuum(context.Background()); err != nil {
				return err
			}
			fmt.Println("Database vacuumed.")
			return nil
		},
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func newStatsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stats",
		Short: "Show library statistics",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			st, err := a.lib.Stats(context.Background())
			if err != nil {
				return err
			}
			fmt.Printf("Edition:   %s (%s)\n", st.Edition.Name, st.Edition.Status)
			fmt.Printf("Articles:  %d\n", st.Articles)
			fmt.Printf("Words:     %d\n", st.Words)
			fmt.Printf("Links:     %d (%d resolved)\n", st.Links, st.Resolved)
			fmt.Printf("Bookmarks: %d\n", st.Bookmarks)
			fmt.Printf("Database:  %s\n", humanBytes(st.DBBytes))
			return nil
		},
	}
}

func newDoctorCmd() *cobra.Command {
	var fixLinks bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check database health and editions",
		Long: `Check SQLite integrity, search-index health and edition state.

Use --fix-links after an interrupted download to resolve link targets and
refresh article/link counts without re-downloading articles.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			ctx := context.Background()
			if err := a.st.Integrity(ctx); err != nil {
				return fmt.Errorf("integrity check failed: %w", err)
			}
			if fixLinks {
				if _, err := a.st.RepairLinks(ctx); err != nil {
					return fmt.Errorf("repair links: %w", err)
				}
				if ed, err := a.lib.Edition(ctx); err == nil && ed.Status == "building" {
					_ = a.st.SetEditionStatus(ctx, ed.ID, "partial")
				}
			}
			st, err := a.lib.Stats(ctx)
			if err != nil {
				return err
			}
			unresolved, _ := a.st.UnresolvedLinkCount(ctx)
			fmt.Println("Database:  ok")
			fmt.Printf("Path:      %s\n", a.cfg.DBPath)
			fmt.Printf("Edition:   %s (%s)\n", st.Edition.Name, st.Edition.Status)
			fmt.Printf("Articles:  %d\n", st.Articles)
			if fixLinks {
				fmt.Printf("Repaired:  %d of %d link targets resolved\n", st.Resolved, st.Links)
			}
			fmt.Printf("Links:     %d (%d resolved, %d unresolved)\n", st.Links, st.Resolved, unresolved)
			if st.Articles == 0 {
				fmt.Println("Library is empty. Run: wiki download --top 10000")
			}
			if st.Edition.Status == "building" || st.Edition.Status == "partial" {
				fmt.Println("Hint: the build is incomplete. Resume with: wiki download --top <N>")
				if unresolved > 0 && !fixLinks {
					fmt.Println("      or repair link targets with: wiki doctor --fix-links")
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&fixLinks, "fix-links", false, "resolve link targets and refresh counts")
	return cmd
}

func newZimCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "zim", Short: "Download and import Kiwix ZIM archives"}
	list := &cobra.Command{
		Use:   "list",
		Short: "List available English Wikipedia Kiwix packs",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _ := config.Default()
			packs, err := zim.ListPacks(context.Background(), cfg.UserAgent)
			if err != nil {
				return err
			}
			for _, p := range packs {
				fmt.Printf("%-24s %-9s %8s  %s\n", p.Name, zim.HumanBytes(p.Size), strconv.Itoa(p.ArticleCount), p.Title)
			}
			return nil
		},
	}
	var pack, dest string
	download := &cobra.Command{
		Use:   "download [pack]",
		Short: "Download a Kiwix pack (top100, best, top1m)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _ := config.Default()
			if len(args) > 0 {
				pack = args[0]
			}
			if dest == "" {
				dest = cfg.DataDir
			}
			pp := &byteProgress{}
			path, err := zim.Download(context.Background(), cfg.UserAgent, pack, dest, pp.update)
			pp.finish()
			if err != nil {
				return err
			}
			fmt.Printf("Downloaded %s\n", path)
			return nil
		},
	}
	download.Flags().StringVar(&pack, "pack", "top100", "pack alias or Kiwix name")
	download.Flags().StringVarP(&dest, "dest", "d", "", "download directory (default data directory)")
	var edition string
	var limit int
	importCmd := &cobra.Command{
		Use:   "import FILE.zim",
		Short: "Import a Kiwix ZIM archive into the offline database",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := load(cmd)
			if err != nil {
				return err
			}
			defer a.close()
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			pp := progress.New("auto")
			ed, err := zim.Import(ctx, a.st, args[0], zim.ImportOptions{Edition: edition, Limit: limit, Progress: func(done, total int, title string) {
				pp.Update("fetching", done, total, title)
			}})
			pp.Finish()
			if err != nil {
				return err
			}
			fmt.Printf("Imported edition %q: %d articles.\n", ed.Name, ed.ArticleCount)
			return nil
		},
	}
	importCmd.Flags().StringVar(&edition, "edition", "zim", "edition name")
	importCmd.Flags().IntVar(&limit, "limit", 0, "maximum articles to import")
	cmd.AddCommand(list, download, importCmd)
	return cmd
}

func showView(lib *library.Library, v library.ArticleView, format string) error {
	switch strings.ToLower(format) {
	case "html", "htm":
		fmt.Print(v.Article.HTML)
	case "md", "markdown":
		md, err := lib.Markdown(context.Background(), v.Article.ID)
		if err != nil {
			return err
		}
		fmt.Print(md)
	default:
		fmt.Printf("%s\n\n%s\n", v.Article.Title, v.Article.Text)
	}
	return nil
}

type byteProgress struct {
	mu   sync.Mutex
	last time.Time
}

func (p *byteProgress) update(done, total int64, name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if done != total && time.Since(p.last) < 200*time.Millisecond {
		return
	}
	p.last = time.Now()
	fmt.Fprintf(os.Stderr, "\r  %s", zim.FormatProgress(done, total, name))
	if total > 0 && done >= total {
		fmt.Fprintln(os.Stderr)
	}
}

func (p *byteProgress) finish() { fmt.Fprintln(os.Stderr) }

func statsLinks(ctx context.Context, a *app) int {
	st, err := a.lib.Stats(ctx)
	if err != nil {
		return 0
	}
	return st.Links
}

func openBrowser(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
