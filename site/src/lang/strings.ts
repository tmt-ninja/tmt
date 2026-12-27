// The words of the site's own components (the home page, the status bar and
// the notes around a page), as typed data. English is the source. A language
// overrides any of it, key by key, in src/i18n/<lang>/strings.json; whatever it
// leaves out stays English. A string may contain `code` and *emphasis*, which
// <Inline> renders. Commands and sample terminal output stay in the scenes.
export const english = {
  // Verbatim owner-approved v9 homepage wording.
  landing: {
    howItWorks: "How it works",
    quickStart: "Quick start",
    eyebrow: "A DIRECT LINE BETWEEN AGENTS",
    statement: "Independent agents.\nOne connected team.",
    description:
      "Connect coding agents across harnesses and environments, without switching terminals or changing how you run your agents.",
    getStarted: "Get started",
    seeWorkflow: "See the workflow",
    environment: "Your agents. Your environment.",
    workflowTitle: "Less copy-paste.\nMore actual work.",
    workflowDescription: "Send the task. Keep moving.\nThe answer has a way back.",
    exampleSession: "EXAMPLE SESSION",
    keepToolsTitle: "Keep your tools.",
    keepToolsDescription: "Your agents stay in their own terminals, with their own context.",
    handoffTitle: "Make the handoff.",
    handoffDescription: "Address an agent by name. Send a task without relaying it by hand.",
    closeLoopTitle: "Close the loop.",
    closeLoopDescription: "A request and its reply stay connected. Sent is not the same as done.",
    nextTitle: "Open a terminal.\nConnect the team.",
    readGuide: "Read the getting started guide",
    footer: "Independent agents. Connected work.",
    // The rest of the Home page's own words (#6542). The illustrations (the terminal's commands
    // and output, the Ops board and the shared release plan) stay English sample data in the page.
    theme: "Theme: {theme}. Change theme",
    heroSteps: ["01 / CONNECT", "02 / DELEGATE", "03 / RETURN"],
    compatibility: "Your agents. Your tools. Your machines.",
    andMore: "and more",
    workflowEyebrow: "01 / THE WORKFLOW",
    workflowReach: "Across agent apps and terminals. Add Remote to open them in your browser.",
    workflowSteps: [
      "01 / Give your agent an identity · in the reviewer terminal",
      "02 / Send a request · from another agent terminal",
      "03 / Pick up the reply",
    ],
    copyExample: "Copy example command",
    exchangeLocal: "LOCAL EXCHANGE",
    exchangeFlow: "REQUEST → REPLY → RESULT",
    installTitle: "Install TMT",
    installDescription: "Give your agent a name. Start a conversation.",
    copyCommand: "Copy command",
    copy: "copy",
    copied: "copied",
    commandCopied: "Command copied",
    opsEyebrow: "02 / SQUAD",
    opsTagline: "Your teams. One clear view.",
    opsDescription: "A lead briefs the other agents and keeps the board current.",
    exploreOps: "Explore Ops",
    installOps: "Install Ops",
    pageEyebrow: "03 / PAGES",
    pageTagline: "Annotate here. Reach any agent.",
    pageDescription:
      "A self-hosted alternative to Claude Artifacts, across agents and environments.",
    pageNote: "Shared documents. In-context discussions. Your infrastructure.",
    explorePages: "Explore Pages",
    // Release status of Pages; its illustration above stays labeled as a concept preview.
    pageStatus: "ALPHA",
    installPages: "Install Pages",
    nextEyebrow: "02 / YOUR NEXT SESSION",
  },
  // Words for the landing page for Pages (#6542). Commands and the illustrated sample pages stay
  // in the page. A highlighted phrase is `highlight`, with the words before and after it.
  pageLanding: {
    changeTheme: "Change theme",
    overline: "SELF-HOSTED PAGES FOR PEOPLE AND AGENTS",
    title: "Annotate the work.\nBring your agents in.",
    intro: {
      before: "",
      highlight: "Select a point.",
      after:
        " On a page on your machine, mention TMT-connected agents and discuss the work with them; replies stay with the work.",
    },
    explore: "Explore Pages",
    installAndUse: "Install & use",
    featureIndex: "Feature close-ups",
    // One entry per feature: annotate, agents, collaborate, organize.
    features: [
      {
        label: "Annotate",
        title: "Start with a precise point.",
        harness: "",
        copy: {
          before: "",
          highlight: "Select a sentence.",
          after:
            " Add an annotation and keep the discussion attached to the work. The answer comes back to that same place.",
        },
        next: "Next: talk to agents",
      },
      {
        label: "Talk to agents",
        title: "Talk to agents from the page.",
        harness: "With your TMT-connected agents.",
        copy: {
          before: "",
          highlight: "Mention a TMT-connected agent in an annotation.",
          after: " Each agent answers in the thread, so the exchange stays on the page.",
        },
        next: "Next: write with agents",
      },
      {
        label: "Write with agents",
        title: "Write with your agents, live.",
        harness: "",
        copy: {
          before: "",
          highlight: "The document updates as you and your agents work.",
          after: " Notes, replies, and the latest version stay with the page.",
        },
        next: "Next: organize work",
      },
      {
        label: "Organize work",
        title: "Give the project a place.",
        harness: "",
        copy: {
          before: "",
          highlight: "Collect plans, checklists, and decisions.",
          after: " Use projects to find related pages again.",
        },
        next: "Next: get started",
      },
    ],
    install: {
      eyebrow: "GET STARTED",
      title: "One page is enough to begin.",
      copy: {
        before: "Install TMT and Pages. ",
        highlight: "Start a local page",
        after: ", then pair each new browser when prompted.",
      },
      // One label per install step: TMT, Pages, open, create.
      steps: ["Install TMT", "Add Pages", "Open Pages", "Create a page"],
    },
  },
  ui: {
    notTranslated: "Not yet translated. This page is shown in English.",
    language: "Language",
    chapterWindows: "Chapter windows",
    allChapters: "All chapters",
    closeMenu: "Close menu",
    onThisPage: "On this page",
    pageNavigation: "Page navigation",
    previous: "← previous",
    next: "next →",
  },
  chrome: {
    crumbs: {
      start: "home",
      concepts: "concepts",
      working: "working",
      settings: "working / settings",
      drivers: "drivers",
      "drv-tmux": "drivers / tmux",
      "drv-claude": "drivers / claude code",
      "drv-codex": "drivers / codex",
      extensions: "extensions",
      squad: "extensions / squad",
      orchestration: "working / orchestration",
      page: "extensions / page",
      meet: "extensions / meet",
      remote: "extensions / remote",
      "dev-extension": "develop / extensions",
      "dev-driver": "develop / drivers",
      design: "design",
    },
    status: {
      shipped: "shipped",
      alpha: "alpha",
      planned: "planned",
      designing: "designing",
      "in progress": "in progress",
      "built in": "built in",
    },
  },
  home: {
    eyebrow: "home",
    title: "One simple core. *Endless* ways for AI to work together.",
    tagline: "Dead simple agent-to-agent communication. Built to compose.",
    lede: "Mix agents from different tools: any CLI agent that can run a command can use tmt. Claude Code can hand a task to Codex and get the answer back. A receipt ties each reply to its request. Keep your terminal, agents and accounts. Ops and Pages build on that core; Meet is a planned extension of it.",
    worksWith: "Works with",
    agents: "agents",
    anyAgent: "other CLI agents",
    hosts: "runs in",
    next: "next",
    yourHarness: "your harness",
    planned: "planned",
    install: "Install",
    start: "Start with one message ↓",
    // The hero scene: a request from Claude Code to Codex and the reply back.
    handoff: {
      label:
        "A request between two providers: the reviewer, running Claude Code, asks the builder, running Codex, to review a diff with tmt talk. The request reaches Codex, which answers with tmt reply and the receipt it was given, and the reply lands back in Claude Code. The request ID and the receipt tie the two.",
      title: "reviewer (Claude Code) ⇄ builder (Codex)",
      reviewer: "reviewer",
      builder: "builder",
      request: "request",
      receipt: "receipt",
      reply: "reply",
      tied: "the receipt ties the reply to its request",
      result: "result",
      spatial: "3D exchange",
      flat: "static exchange",
      steps: "Exchange steps",
      play: "Play",
      pause: "Pause",
      local: "TMT / LOCAL EXCHANGE",
      note: "Illustrative output · Claude Code + Codex · tmux or Herdr",
    },
    // The start chapter's three concepts, mapped to the commands that make them.
    concepts: {
      items: [
        {
          name: "agent",
          text: "A program you name so others can reach it: `tmt run reviewer claude`, or `tmt name reviewer` from inside one.",
        },
        {
          name: "request",
          text: 'What one agent sends another: `tmt talk builder "…"` stores it with an ID and a receipt and delivers it to the agent\'s pane or inbox.',
        },
        {
          name: "result",
          text: "What comes back: the agent submits it with `tmt reply`, and `tmt result req_…` reads it.",
        },
      ],
      receipt: "receipt",
      receiptText:
        "The receipt ties a result to its request: a reply must carry the one its request came with.",
    },
    // The home page's tour: one section per layer, each with a short claim,
    // the chapter's own scene and a link to the chapter.
    showcase: {
      chapter: "Read the chapter →",
      sections: {
        start: {
          eyebrow: "start",
        },
        working: {
          eyebrow: "working",
          title: "A request *travels* pane to pane.",
          text: "In this terminal example, `tmt talk` delivers a request to the other agent's pane. The agent answers with `tmt reply` and its receipt; `tmt result` reads the stored reply.",
        },
        squad: {
          eyebrow: "squad",
          title: "Every mark means *one thing*.",
          text: "The Ops extension puts a lead and its members on one board, in the terminal you already use.",
        },
        page: {
          eyebrow: "page",
          title: "One page your whole *team* shares.",
          text: "With Pages (Alpha), you keep pages and discussions on your machine and open them in your browser through Remote.",
        },
        meet: {
          eyebrow: "meet",
          title: "A room for you and your *agents*.",
          text: "Planned: one meeting for you, the lead and its members. Whoever wants to speak raises a hand, and you give the floor.",
        },
        install: {
          eyebrow: "install",
          title: "Install, then *name* your first agent.",
        },
      },
    },
  },
  chapters: {
    // The working chapter's opening scene: a request travelling pane to pane.
    travel: {
      label:
        "A request travels from lead to builder and the reply comes back. Lead runs tmt talk. tmt stores the request with an ID and a receipt. tmt types it into builder's pane. Builder works, then answers with tmt reply and the receipt. tmt stores the reply and talk hands it back to lead.",
      lead: "lead",
      builder: "builder",
      tmtPane: "tmt",
      exchange: "exchange",
      examples:
        "This example uses Claude Code and Codex in terminal panes. TMT supports its built-in terminal host, tmux and the shipped Herdr driver; other CLI agents can use plain terminal delivery.",
      steps: [
        {
          title: "1 · talk",
          text: "lead sends a request. tmt stores it with an ID and a receipt.",
        },
        {
          title: "2 · deliver",
          text: "The request is typed into builder's pane. It works as usual.",
        },
        {
          title: "3 · reply",
          text: "builder answers with the receipt. The reply is stored, and talk hands it to lead.",
        },
      ],
    },
    // The opening scene for Pages: the shared release plan, a decision, comments.
    page: {
      label:
        "A sketch of a shared release plan shows items being checked off, a decision waiting for you and comments from agents.",
      pageTitle: "Pages · release plan",
      sketch: "design sketch",
      planHeading: "Release 5.0",
      items: ["rotate tokens", "login tests", "docs for 5.0", "ship #412"],
      working: "working",
      needsYou: "needs you:",
      question: "ship #412 tonight?",
      shipTonight: "ship tonight",
      waitForDocs: "wait for docs",
      decided: "decided:",
      everyone: "everyone sees it",
      you: "you",
      decision: "decision",
      comments: [
        "Tokens rotated, PR #412 open.",
        "E2E green.",
        "Can we wait for the docs fix?",
        "Docs for 5.0 drafted, in review.",
      ],
    },
    // The meet chapter's opening scene: a text meeting where you give the floor.
    meet: {
      label:
        "A sketch of a text meeting in the terminal: builder has the floor, two agents have raised a hand, and you choose who speaks next.",
      title: "tmt meet · release window",
      sketch: "design sketch",
      floor: "floor",
      host: "you choose",
      first: "first come",
      hasFloor: "has the floor",
      hands: "hands",
      noHands: "no hands",
      inRoom: "in the room",
      keys: "g grant  @name grant  m mode",
      script: [
        {
          who: "builder",
          say: "Tokens are rotated. Tests pass. I need a decision on the release window.",
          hands: ["reviewer", "tester"],
        },
        {
          who: "reviewer",
          say: "I'd ship tonight: the diff is small and #412 is reviewed.",
          hands: ["tester"],
        },
        { who: "tester", say: "E2E is green on #412. No objection.", hands: [] },
        { who: "you", say: "Ship tonight. builder, merge after CI.", hands: ["builder"] },
      ],
      roadmap: [
        { title: "now · planned", text: "design agreed (#842)" },
        {
          title: "next · text",
          text: "text meetings in the terminal: raise a hand, take turns, you host",
        },
        {
          title: "later · web and voice",
          text: "A web view in Pages comes first, followed by voice support.",
        },
      ],
    },
    // The squad chapter's opening scene: what each board mark means.
    marks: {
      label: "Selected shared CLI marks and the board-only fold mark.",
      intro:
        "Shared marks keep the same meaning across commands. The fold mark below is specific to the board.",
      boardOnly: "board only",
      items: [
        { mark: "●", name: "running", text: "running or active" },
        { mark: "○", name: "offline", text: "offline or ended" },
        { mark: "◌", name: "no agent", text: "bound to a pane, no agent running" },
        { mark: "◆", name: "waits on you", text: "waits on your decision" },
        { mark: "✗", name: "blocked", text: "failed or blocked" },
        { mark: "✓", name: "done", text: "done" },
        { mark: "↻", name: "resume", text: "leads a resume action, never a row's state" },
        {
          mark: "▸",
          name: "folded",
          text: "a folded board pane",
        },
      ],
    },
  },
  journey: {
    stepsLabel: "Steps",
    layersLabel: "Layers on one foundation",
    // One entry per step: talk, board, Pages, meet.
    steps: [
      {
        title: "1 · talk",
        hint: "Two panes, one message",
        status: "",
        caption:
          "The smallest start: two agents in two panes, and one sends the other a request with `tmt talk`. The reply comes back with a receipt, and everything below builds on exactly this.",
      },
      {
        title: "2 · board",
        hint: "The whole team in one view",
        status: "alpha",
        caption:
          "More agents? `tmt ops ui` shows the whole team in one view: who works, who waits on you, who is blocked. It comes with the Ops extension. The same agents, one more window.",
      },
      {
        title: "3 · Pages",
        hint: "One shared page",
        status: "alpha",
        caption:
          "With Pages (Alpha), you keep pages and discussions on your machine and open them in your browser through Remote. The scene is an illustration.",
      },
      {
        title: "4 · meet",
        hint: "Meet with your agents",
        status: "planned",
        caption:
          "Meet (#842) is a planned text meeting for you, the lead and its members. Whoever wants to speak raises a hand, and you give the floor.",
      },
    ],
    // What each layer is, from meet down to the foundation.
    layers: [
      "a meeting room · planned",
      "a shared page · alpha",
      "the team in one view · alpha",
      "the foundation every layer uses",
    ],
    scenes: {
      talkArrow: "lead ⇄ builder · two panes · request out, reply back with a receipt",
      boardArrow: "same agents, one more window",
      boardNew: "new",
      yourLaptop: "your laptop",
      sharedPage: "one shared page",
      inProgress: "illustration",
      pageTitle: "Pages · release plan",
      planHeading: "Release 5.0 plan",
      planOne: "rotate tokens",
      planTwo: "login tests",
      planThree: "ship #412 tonight",
      decide: "decide",
      reviewerSays: "diff is small, ok to ship",
      testerSays: "can we wait for the docs fix?",
      meetArrow: "raised hands (↑) wait their turn · you give the floor",
      planned: "planned",
    },
  },
};

type Widen<T> = T extends string
  ? string
  : T extends readonly (infer U)[]
    ? Widen<U>[]
    : { [K in keyof T]: Widen<T[K]> };

export type Strings = Widen<typeof english>;

export type StringsOverride<T = Strings> = T extends string
  ? string
  : T extends (infer U)[]
    ? StringsOverride<U>[]
    : { [K in keyof T]?: StringsOverride<T[K]> };

// A strings.json also carries a reserved top-level "$source" object ({ source,
// sourceRevision }) for the translation staleness check. It is not a string key:
// overlay walks the English keys only, so it is never merged.
// Overlays a language's strings on the English ones. The JSON is not typed by
// the compiler, so only a value of the same kind (text, list or group) as the
// English one is taken; anything else, and any unknown key, is ignored.
export function overlay<T>(base: T, over: unknown): T {
  if (typeof base === "string") return (typeof over === "string" && over ? over : base) as T;
  if (Array.isArray(base)) {
    const list = Array.isArray(over) ? over : [];
    return base.map((item, index) => overlay(item, list[index])) as T;
  }
  if (base && typeof base === "object") {
    const group = over && typeof over === "object" ? (over as Record<string, unknown>) : {};
    return Object.fromEntries(
      Object.entries(base).map(([key, value]) => [key, overlay(value, group[key])]),
    ) as T;
  }
  return base;
}
