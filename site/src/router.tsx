import {
  createHashHistory,
  createRootRoute,
  createRoute,
  createRouter,
  redirect,
} from "@tanstack/react-router";
import { PagesLanding } from "./page/PagesLanding";
import { HomePage } from "./home/HomePage";
import { Layout } from "./components/Layout";
import { languages, splitLang, withLang } from "./lang/languages";

const homeAnchors = new Set([
  "top",
  "install",
  "workflow",
  "squad",
  "squad-demo",
  "page",
  "page-demo",
  "start",
]);

const root = createRootRoute({
  component: Layout,
  notFoundComponent: Layout,
  beforeLoad: ({ location }) => {
    const pathname = location.pathname.replace(/^\/zh(?=\/|$)/, "/zh-hant");
    const { lang, path } = splitLang(pathname);
    const home = withLang(lang, "/");
    const route = pathname.replace(/\/+$/, "");
    if (route === "/colab") {
      throw redirect({ to: "/page/", search: location.search, hash: location.hash, replace: true });
    }
    const hash = location.hash.replace(/^colab(?=-demo$|$)/, "page");
    const isPagesLanding = route === "/page";
    if (
      (path !== "/" && !isPagesLanding) ||
      pathname !== location.pathname ||
      (path === "/" && hash !== location.hash)
    ) {
      throw redirect({
        to: home,
        hash:
          path === "/" && homeAnchors.has(hash)
            ? hash
            : path === "/extensions/squad"
              ? "squad"
              : path === "/extensions/colab"
                ? "page"
                : undefined,
        search: location.search,
        replace: true,
      });
    }
  },
});

export const routeTree = root.addChildren([
  ...languages.map((language) =>
    createRoute({
      getParentRoute: () => root,
      path: withLang(language.code, "/"),
      component: HomePage,
    }),
  ),
  createRoute({ getParentRoute: () => root, path: "/page", component: PagesLanding }),
]);

// A preview hosted at an unknown path (SITE_BASE=./) routes in the hash
// instead, since only that host knows its own path.
const hashed = import.meta.env.VITE_SITE_HISTORY === "hash";

export const router = createRouter({
  routeTree,
  trailingSlash: "preserve",
  history: hashed ? createHashHistory() : undefined,
  // Vite's base ("/tmt/" on GitHub Pages) without its trailing slash.
  basepath: hashed ? "/" : import.meta.env.BASE_URL.replace(/\/$/, "") || "/",
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
