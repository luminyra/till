# till console

The web console of [till](../README.md#the-web-console): a single-page application that calls till's admin API as an operator who signed in at [ward](https://github.com/luminyra/ward). It is a static site, built and deployed apart from till.

It shows what was paid and refunded by currency and provider, finds payments by any of their IDs, and follows one through its timeline, refunds, disputes and ledger entries. It lists customers' credit, subscriptions, disputes, the daily reconciliation with its problems, the ledger's accounts and the audit log. An administrator also refunds, grants credit, cancels and resumes subscriptions and runs a day's reconciliation again; someone with the role for settings sets up the payment providers, the apps, and their plans and packs; everyone else reads.

## Build

Node 24 and pnpm, which `package.json` pins:

```sh
pnpm install --frozen-lockfile
pnpm build          # dist/
pnpm lint && pnpm types:check && pnpm test
```

For live reloading against a running till, `TILL_SERVER=http://127.0.0.1:8081 pnpm dev` serves the console and proxies `/v1/` to till's admin API. It needs a `public/config.json`, which git ignores, with `"server": "/"`, and the dev server's address registered as [below](#configure).

## Code

The console has the [console look](https://github.com/luminyra/theme#console-look), which is `console.css` of [@luminyra/theme](https://github.com/luminyra/theme). Its shell, tables, forms, dialogs and overview parts, and signing in at ward, are [@luminyra/console](https://github.com/luminyra/theme/tree/main/console), which Luminyra's consoles share. Those parts are not in this repository: a change to one is made there, and `package.json` names the commit it comes from. `src/components` holds what only this console has. They are [shadcn/ui](https://ui.shadcn.com) on [Base UI](https://base-ui.com) in a [TailAdmin](https://tailadmin.com)-like layout, green as the brand color (others can be picked), [TanStack](https://tanstack.com) Router, Query and Table, [react-hook-form](https://react-hook-form.com) with [zod](https://zod.dev), [Recharts](https://recharts.org), [i18next](https://www.i18next.com) and [Motion](https://motion.dev). Text is in `src/locales/en.json` and `zh.json`, set in IBM Plex Sans, bundled from [Fontsource](https://fontsource.org).

`pnpm look` serves the console over made-up data, and lets everyone in; no till or ward has to run. `pnpm test:browser` builds that and opens every page and its states, in both languages and schemes and at three widths, under the policy of `deploy/nginx.conf.template`, and checks them with axe and by the keyboard; run `pnpm exec playwright install chromium` once before.

`src/features` holds a folder per page, `src/components` the parts pages share, and `src/lib` the API client, signing in, the queries and the logic that `pnpm test` covers. The flow, the success rate and the reasons for failures on the overview are of the newest 1,000 payments made in the range at most, which the page says when there are more. Two rules are worth knowing:

- **Amounts** are whole numbers in the currency's smallest unit, as till and Stripe have them, and are written and read without floating point (`src/lib/money.ts`). The decimals of a currency are [Stripe's](https://docs.stripe.com/currencies); an app's own credit, such as points, has none.
- **A change is made once.** What a refund or a grant is about to do is shown before it is sent. Its idempotency key stays the same until till has answered (`src/lib/idempotency.ts`), so a form sent again after the network failed repeats the first attempt instead of making another. The key is kept by the open page: after a reload, look at the payment or the statement first.

## In bridge

[bridge](https://github.com/luminyra/bridge), the console of all services, shows these pages too. It installs this directory from git as `till-console` and imports `till-console/embed` (`src/embed.tsx`): the whole console without its frame, a card for its first page, and what till knows of one customer (`src/features/embed`). bridge signs the operator in and picks the app. [Embedding a console](https://github.com/luminyra/theme/blob/main/console/README.md#embedding-a-console) says how the two fit together. `src/app.tsx` and `src/main.tsx` are of the console that stands alone.

## Configure

`config.json`, beside `index.html`, names ward, the console's app there and till's admin API:

```json
{ "issuer": "https://auth.example.com", "client_id": "<the console's app>", "server": "https://till-admin.example.com" }
```

- `issuer` is ward's `issuer`, where operators sign in, the same as till's `auth.issuer`.
- `client_id` is the ID of the console's app in ward, the same as till's `admin.console_app`.
- `server` is where till's admin API (`admin.addr`) is reached: an address, whose till lists the console's origin in `admin.cors_origins`, or `/` for the console's own origin behind one reverse proxy that passes `/v1/` on.
- `look_domain`, optional, is the domain above ward and the consoles of a deployment, such as `example.com`, and the same in all of them and in ward's configuration. What is picked in one console, the language, the theme color and the light or dark scheme, and the language or the scheme picked on ward's login page, are then [those of all](https://github.com/luminyra/theme/tree/main/console#one-look-in-all-of-a-deployments-consoles). Without it each console keeps its own.

The app in ward is one of its own, with nobody but operators, and needs:

- the console's address, such as `https://pay-console.example.com/`, as a redirect URI and a post-logout redirect URI;
- the console's origin among its allowed origins, for the token endpoint;
- no sign-up, so that nobody makes themselves an account;
- users with the role `till.admin`, who may refund, grant credit and cancel, `till.settings`, who may change the providers, the apps and what they sell, or `till.viewer`, who may only read. Neither of the first two includes the other.

The console has no sign-in form: without a session it goes straight to ward's login page, and comes back to the page that was asked for. A page of its own shows only when that failed. It is an OpenID Connect public client: the authorization code flow with PKCE (`S256`), `state` and `nonce` (`src/lib/ward.ts` sets it up; the flow is `lib/ward` and `lib/oidc` of `@luminyra/console`). The tokens stay in the tab's sessionStorage, the access token is renewed a minute before it expires, and signing out goes through ward's logout. No secret of ward's or till's is in the console. What an operator may do is decided by till at every call; the console only leaves out the buttons.

## Deploy

Upload `dist/` and a `config.json` to any static host or CDN, or run the nginx image:

```sh
docker build -t till-console .
docker run -p 8080:80 -e WARD_ISSUER=https://auth.example.com -e TILL_CONSOLE_APP=<the console's app> \
  -e TILL_SERVER=https://till-admin.example.com till-console
```

The image writes `config.json` from the three variables, all required, and the optional `LOOK_DOMAIN` at start and serves the console with the headers below. On another host, set them yourself:

- `Content-Security-Policy: default-src 'self'; img-src 'self' data: https://images.luminyra.dev https://auth.example.com; style-src 'self'; script-src 'self'; connect-src 'self' https://auth.example.com https://till-admin.example.com; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`, with ward's and till's origins in `connect-src`, and ward's in `img-src`, for the icons of apps;
- `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff` and `X-Frame-Options: DENY`;
- `Cache-Control: no-cache` for `index.html`, `no-store` for `config.json`, and a long immutable lifetime for `assets/`, whose names carry their content hash.

Serve it over HTTPS: the access token travels in every request's `Authorization` header, and browsers offer the cryptography that signing in needs to secure origins alone.
