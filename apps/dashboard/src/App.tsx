import { XStack, YStack } from "@tamagui/stacks";
import type { FormEvent } from "react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { SignInConfig } from "./auth";
import {
  authorizationUrl,
  finishSignIn,
  loadSignInConfig,
  readToken,
  writeToken
} from "./auth";
import { BodyText } from "./components/ui/body-text";
import { Button } from "./components/ui/button";
import { Card } from "./components/ui/card";
import { HeadingText } from "./components/ui/heading-text";
import { Input } from "./components/ui/input";
import { Tabs } from "./components/ui/tabs";
import { createManagementClient, Unauthorized } from "./management";
import { Accounts, Config, Models } from "./Panes";
import { loadRouterUrl } from "./router";
import { ErrorAlert } from "./ui";
import { Usage } from "./Usage";

const TABS = {
  usage: "Usage",
  accounts: "Accounts",
  models: "Models",
  config: "Config"
};
type Tab = keyof typeof TABS;
const currentTab = (): Tab => {
  const tab = location.hash.slice(1);
  return tab in TABS ? (tab as Tab) : "usage";
};

export function App() {
  // null until config.json and any sign-in callback have been handled.
  const [router, setRouter] = useState<string | null>(null);
  const [signIn, setSignIn] = useState<SignInConfig | null>(null);
  const [token, setToken] = useState(readToken);
  const [message, setMessage] = useState("");

  const signOut = useCallback((reason = "") => {
    writeToken("");
    setToken("");
    setMessage(reason);
  }, []);
  const signedIn = useCallback((value: string) => {
    writeToken(value);
    setToken(value);
    setMessage("");
  }, []);

  useEffect(() => {
    void (async () => {
      const origin = await loadRouterUrl();
      const params = new URLSearchParams(location.search);
      if (params.has("code") || params.has("error")) {
        history.replaceState(null, "", location.pathname + location.hash);
        try {
          signedIn(await finishSignIn(params, origin, location));
        } catch (failed) {
          setMessage(`Sign-in failed: ${(failed as Error).message}`);
        }
      }
      setRouter(origin);
      setSignIn(await loadSignInConfig(origin));
    })();
  }, [signedIn]);

  const api = useMemo(
    () =>
      router === null || !token
        ? null
        : createManagementClient({ router, token, onUnauthorized: signOut }),
    [router, token, signOut]
  );

  return (
    <YStack minHeight="100vh" backgroundColor="$canvas">
      <XStack
        render="header"
        alignItems="center"
        justifyContent="space-between"
        gap="$md"
        paddingHorizontal="$lg"
        paddingVertical="$sm"
        borderBottomWidth={1}
        borderColor="$hairline">
        <BodyText size="lg" fontWeight="700">
          mindctl
        </BodyText>
        {api && (
          <Button variant="ghost" size="sm" onPress={() => signOut()}>
            <Button.Text>Sign out</Button.Text>
          </Button>
        )}
      </XStack>
      <YStack
        render="main"
        padding="$lg"
        gap="$md"
        width="100%"
        maxWidth={1280}
        marginHorizontal="auto">
        {router === null ? null : api ? (
          <Dashboard api={api} />
        ) : (
          <SignIn
            router={router}
            config={signIn}
            message={message}
            setMessage={setMessage}
            onSignedIn={signedIn}
          />
        )}
      </YStack>
    </YStack>
  );
}

function Dashboard({
  api
}: {
  api: NonNullable<ReturnType<typeof createManagementClient>>;
}) {
  const [tab, setTab] = useState(currentTab);
  // Tabs follows `value` only when it remounts, so remount it when the hash
  // changes from outside (back/forward or a link), not after a click.
  const [generation, setGeneration] = useState(0);
  const shown = useRef(tab);
  useEffect(() => {
    const onHash = () => {
      const next = currentTab();
      if (next === shown.current) return;
      shown.current = next;
      setTab(next);
      setGeneration(value => value + 1);
    };
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  return (
    <Tabs
      key={generation}
      value={tab}
      tabStyle="underline"
      onValueChange={value => {
        shown.current = value as Tab;
        setTab(value as Tab);
        location.hash = value;
      }}>
      <Tabs.Header>
        {Object.entries(TABS).map(([value, label]) => (
          <Tabs.Header.Item key={value} value={value}>
            {label}
          </Tabs.Header.Item>
        ))}
      </Tabs.Header>
      <Tabs.Content paddingTop="$md">
        <Tabs.Content.Item value="usage">
          <Usage api={api} />
        </Tabs.Content.Item>
        <Tabs.Content.Item value="accounts">
          <Accounts api={api} />
        </Tabs.Content.Item>
        <Tabs.Content.Item value="models">
          <Models api={api} />
        </Tabs.Content.Item>
        <Tabs.Content.Item value="config">
          <Config api={api} />
        </Tabs.Content.Item>
      </Tabs.Content>
    </Tabs>
  );
}

function SignIn({
  router,
  config,
  message,
  setMessage,
  onSignedIn
}: {
  router: string;
  config: SignInConfig | null;
  message: string;
  setMessage: (message: string) => void;
  onSignedIn: (token: string) => void;
}) {
  const [value, setValue] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(event: FormEvent) {
    event.preventDefault();
    const candidate = value.trim();
    setValue("");
    setBusy(true);
    try {
      // A 401 reports itself through onUnauthorized.
      await createManagementClient({
        router,
        token: candidate,
        onUnauthorized: setMessage
      }).models();
      onSignedIn(candidate);
    } catch (failed) {
      if (!(failed instanceof Unauthorized))
        setMessage(`Could not reach mindctl: ${(failed as Error).message}`);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card
      cardStyle="none"
      cursor="default"
      maxWidth={420}
      width="100%"
      marginHorizontal="auto"
      marginTop="$xl">
      <form onSubmit={submit}>
        <YStack gap="$md">
          <HeadingText level={1}>Sign in</HeadingText>
          {config && (
            <Button
              variant="primary"
              onPress={() =>
                authorizationUrl(config, location).then(
                  url => location.assign(url),
                  (failed: Error) =>
                    setMessage(`Could not start sign-in: ${failed.message}`)
                )
              }>
              <Button.Text>Sign in with single sign-on</Button.Text>
            </Button>
          )}
          <YStack gap="$xs">
            <label htmlFor="token">
              <BodyText size="sm" fontWeight="600">
                Management token
              </BodyText>
            </label>
            <Input>
              <Input.TextBox>
                <Input.TextBox.Value
                  name="token"
                  type="password"
                  autoComplete="current-password"
                  required
                  value={value}
                  onChange={(event: CustomEvent<string>) =>
                    setValue(event.detail)
                  }
                />
              </Input.TextBox>
            </Input>
            <BodyText size="xs" color="$subtle">
              The value of the environment variable named by
              management.token_env.
            </BodyText>
          </YStack>
          <Button
            type="submit"
            variant={config ? "outlined" : "primary"}
            disabled={busy}>
            <Button.Text>Sign in</Button.Text>
          </Button>
          <ErrorAlert>{message}</ErrorAlert>
        </YStack>
      </form>
    </Card>
  );
}
