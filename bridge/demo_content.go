package main

// demoRepo is the invented vocabulary of one fake project; nothing here comes from a real machine.
type demoRepo struct {
	name, machine, home string
	files               [2]string
	symbol              string
	diff                []string
	test, testDesc      string
	testOut             string
	question            string
	options             [3]string
	prompts             []string
	summaries           []string
}

var demoRepos = []demoRepo{
	{
		name: "api-gateway", machine: "laptop", home: "/Users/dev/src",
		files:  [2]string{"src/middleware/index.ts", "src/routes/orders.ts"},
		symbol: "rateLimit",
		diff: []string{
			`       12    import { auth } from "../middleware/auth";`,
			`       13 +  import { rateLimit } from "../middleware/rate-limit";`,
			`       14 -  router.post("/v1/orders", auth, createOrder);`,
			`       14 +  router.post("/v1/orders", auth, rateLimit(60), createOrder);`,
		},
		test: "npm test", testDesc: "Run the unit tests", testOut: "Tests: 128 passed, 128 total",
		prompts: []string{
			"add rate limiting to the /v1/orders route",
			"return 429 with a Retry-After header when the limit is hit",
		},
		summaries: []string{"The orders route now has a limit of 60 requests a minute.", "Clients now get 429 and Retry-After."},
	},
	{
		name: "docs-site", machine: "laptop", home: "/Users/dev/src",
		files:  [2]string{"docs/guide/install.md", "docs/.vitepress/config.ts"},
		symbol: "sidebar",
		diff: []string{
			`        8    sidebar: [`,
			`        9 +    { text: "Install", link: "/guide/install" },`,
			`       10      { text: "Quick start", link: "/guide/start" },`,
		},
		test: "npm run build", testDesc: "Build the docs site", testOut: "build complete in 4.21s",
		prompts: []string{
			"write an install page and link it from the sidebar",
			"fix the broken links that the build reports",
		},
		summaries: []string{"The install page is in docs/guide and in the sidebar.", "The build has no broken links now."},
	},
	{
		name: "billing-svc", machine: "build-box", home: "/home/dev/src",
		files:  [2]string{"internal/invoice/retry.go", "internal/invoice/client.go"},
		symbol: "RetryPolicy",
		diff: []string{
			`       31    func (c *Client) Charge(ctx context.Context, inv Invoice) error {`,
			`       32 -      return c.do(ctx, inv)`,
			`       32 +      return c.retry.Do(ctx, func() error { return c.do(ctx, inv) })`,
		},
		test: "go test ./internal/...", testDesc: "Run the Go tests", testOut: "ok  	billing/internal/invoice	0.412s",
		question: "Which retry policy should the payment client use?",
		options:  [3]string{"Exponential backoff, 5 tries", "Fixed delay of 2 s, 3 tries", "Type something else"},
		prompts: []string{
			"add retries to the payment client",
			"make the invoice job idempotent",
		},
		summaries: []string{"Charge now retries with the selected policy.", "The invoice job skips invoices that it already sent."},
	},
	{
		name: "billing-svc", machine: "build-box", home: "/home/dev/src",
		files:  [2]string{"cmd/migrate/main.go", "db/migrations/0042_add_currency.sql"},
		symbol: "currency",
		diff: []string{
			`        1 +  ALTER TABLE invoices ADD COLUMN currency char(3) NOT NULL DEFAULT 'EUR';`,
			`        2 +  CREATE INDEX invoices_currency_idx ON invoices (currency);`,
		},
		test: "make migrate-test", testDesc: "Run the migration tests", testOut: "PASS: 14 migrations applied and rolled back",
		prompts: []string{
			"add a currency column to invoices",
			"backfill the currency for old invoices",
		},
		summaries: []string{"Migration 0042 adds the currency column.", "The backfill job is in cmd/migrate."},
	},
	{
		name: "web-app", machine: "laptop", home: "/Users/dev/src",
		files:  [2]string{"src/components/Cart.test.tsx", "src/components/Cart.tsx"},
		symbol: "useCart",
		diff: []string{
			`       44 -    const total = items.reduce((s, i) => s + i.price, 0);`,
			`       44 +    const total = items.reduce((s, i) => s + i.price * i.qty, 0);`,
		},
		test: "npm run test -- Cart", testDesc: "Run the cart tests", testOut: "Tests: 23 passed, 23 total",
		prompts: []string{
			"the cart total ignores the quantity, fix it",
			"add a test for an empty cart",
		},
		summaries: []string{"The total now uses price times quantity.", "Cart.test.tsx has an empty-cart test."},
	},
	{
		name: "ingest-worker", machine: "build-box", home: "/home/dev/src",
		files:  [2]string{"src/queue/consumer_test.go", "src/queue/consumer.go"},
		symbol: "Ack",
		diff: []string{
			`       77    if err := h.Handle(ctx, msg); err != nil {`,
			`       78 -      return err`,
			`       78 +      return msg.Nack(ctx, requeueDelay)`,
			`       79    }`,
		},
		test: "go test -race ./src/queue/", testDesc: "Run the queue tests with the race detector", testOut: "ok  	ingest/src/queue	1.903s",
		prompts: []string{
			"failed messages are lost, requeue them with a delay",
			"add a metric for the requeue count",
		},
		summaries: []string{"Failed messages now go back to the queue after 30 s.", "The requeue counter is exported."},
	},
	{
		name: "cli-tools", machine: "laptop", home: "/Users/dev/src",
		files:  [2]string{"README.md", "cmd/fmtlog/main.go"},
		symbol: "flag.Parse",
		diff: []string{
			`       19 +  color := flag.Bool("color", true, "color the log levels")`,
			`       20    flag.Parse()`,
		},
		test: "go build ./...", testDesc: "Build all commands", testOut: "(no output)",
		prompts: []string{
			"add a --color flag to fmtlog",
			"document the new flag in the README",
		},
		summaries: []string{"fmtlog has a --color flag.", "The README shows the flag."},
	},
	{
		name: "search-index", machine: "build-box", home: "/home/dev/src",
		files:  [2]string{"tests/test_tokenize.py", "indexer/tokenize.py"},
		symbol: "tokenize",
		diff: []string{
			`       15 -      return text.lower().split()`,
			`       15 +      return [t for t in WORD_RE.findall(text.lower()) if t not in STOP]`,
		},
		test: "pytest -q tests/", testDesc: "Run the Python tests", testOut: "41 passed in 2.07s",
		prompts: []string{
			"skip stop words when you tokenize",
			"speed up the reindex job",
		},
		summaries: []string{"The tokenizer drops stop words now.", "Reindex runs in batches of 500."},
	},
}

var demoReplies = []string{
	"Got it. I'll take a look.",
	"Sure. Let me check the code first.",
	"OK. I'll make that change.",
}

var demoVerbs = []string{"Thinking", "Pondering", "Working", "Reticulating", "Cooking"}

var demoSketchReplies = []string{
	"I see a sketch with boxes and arrows: a client, a queue and two workers. I will wire the queue between them.",
	"I see a small layout sketch: a header, a list on the left and a detail pane on the right. I will build that layout.",
}
