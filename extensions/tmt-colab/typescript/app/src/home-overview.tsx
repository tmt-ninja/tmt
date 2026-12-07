import { getRouteApi, Link } from '@tanstack/react-router';
import { useMemo } from 'react';
import { AppHeader } from './app-header.js';
import { useHomeSpace } from './home-space.js';
import { FileText } from 'lucide-react';
import { browserUiClasses as ui } from '@tmt/browser-ui/static';
import { homeOverview, type HomeOverview } from './home-overview-model.js';
import { HomeTitleLink, type HomeTitleHints } from './home-titles.js';
import { pageTitle, pageUpdate } from './page-index.js';
import { pageLinkKey } from './page-link.js';
import { text } from './strings.js';
import type { PageSummary } from './transport.js';
import './home-overview.css';

const t = text.homeOverview;

/** A page's mark: the list carries no page icon, so every card shows the same neutral one. */
function PageMark() {
  return (
    <span className="home-overview-mark" aria-hidden="true">
      <FileText />
    </span>
  );
}

function NeedsRow({ page, hints }: { page: PageSummary; hints?: HomeTitleHints }) {
  const title = pageTitle(page);
  const context = [...(page.projects ?? []), page.summary?.author].filter(Boolean).join(' · ');
  return (
    <li className="home-overview-need">
      <PageMark />
      <span className="home-overview-need-text">
        <span className="home-overview-need-title">
          <HomeTitleLink page={page} hints={hints} />
        </span>
        {context && <span className="home-overview-meta">{context}</span>}
      </span>
      {page.summary?.waiting && <span className="home-overview-waiting">{t.waiting}</span>}
      <Link
        className={ui.action}
        to="/pages/$pageId"
        params={{ pageId: page.id }}
        aria-label={t.openPage(title)}
        onKeyDown={pageLinkKey}
      >
        {t.open}
      </Link>
    </li>
  );
}

function RecentCard({
  page,
  now,
  hints,
}: {
  page: PageSummary;
  now: number;
  hints?: HomeTitleHints;
}) {
  const update = pageUpdate(page.lastUpdateAtMs, now);
  return (
    <li className="home-overview-card">
      <PageMark />
      <span className="home-overview-card-title">
        <HomeTitleLink page={page} hints={hints} />
      </span>
      <span className="home-overview-meta">
        {update.dateTime ? (
          <time dateTime={update.dateTime} title={update.absolute}>
            {update.label}
          </time>
        ) : (
          update.label
        )}
        {page.summary?.author && ` · ${page.summary.author}`}
      </span>
    </li>
  );
}

/** Home's content (n3, #7113). It draws no top band and no crumb: the shell's pill row is its top. */
export function HomeOverviewView({
  overview,
  now,
  hints,
}: {
  overview: HomeOverview;
  now: number;
  hints?: HomeTitleHints;
}) {
  return (
    <div className="home-overview" data-home-overview>
      <header className="home-overview-head">
        <h1 className="home-overview-greeting">{t.greeting[overview.greeting]}</h1>
        <p className="home-overview-summary">
          {t.summary(overview.needs.length, overview.waiting)}
        </p>
      </header>
      <section className="home-overview-section" aria-labelledby="home-overview-needs">
        <h2 id="home-overview-needs" className="home-overview-heading">
          {t.needsYou}
          {overview.needs.length > 0 && (
            <span className="home-overview-count">{overview.needs.length}</span>
          )}
        </h2>
        {overview.needs.length ? (
          <ul className="home-overview-needs">
            {overview.needs.map((page) => (
              <NeedsRow key={page.id} page={page} hints={hints} />
            ))}
          </ul>
        ) : (
          <p className="home-overview-empty">{t.nothingNeedsYou}</p>
        )}
      </section>
      <section className="home-overview-section" aria-labelledby="home-overview-recent">
        <h2 id="home-overview-recent" className="home-overview-heading">
          {t.recent}
        </h2>
        {overview.recent.length ? (
          <ul className="home-overview-recent">
            {overview.recent.map((page) => (
              <RecentCard key={page.id} page={page} now={now} hints={hints} />
            ))}
          </ul>
        ) : (
          <p className="home-overview-empty">{t.noRecent}</p>
        )}
      </section>
    </div>
  );
}

const homeRoute = getRouteApi('/');
const rootRoute = getRouteApi('__root__');

/** The `/` route: the overview of the list Home already reads, measured from when it was read. */
export function HomeOverviewRoute() {
  const space = homeRoute.useLoaderData();
  const { transport } = rootRoute.useRouteContext();
  const { pages, hints } = useHomeSpace(space);
  const now = space.readAt;
  const overview = useMemo(() => homeOverview(pages, new Date(now)), [pages, now]);
  return (
    <section className="home-overview-page tmt-ui-page" data-home>
      <AppHeader
        title={t.title}
        titleVisible={false}
        remote={{ deviceName: transport.backendName }}
      />
      <HomeOverviewView overview={overview} now={now} hints={hints} />
    </section>
  );
}
