/* -------------------------------------------------------------------

                      🗲 Storm Software - Mindctl

 This code was released as part of the Mindctl project. Mindctl
 is maintained by Storm Software under the Apache-2.0 license, and is
 free for commercial and private use. For more information, please visit
 our licensing page at https://stormsoftware.com/licenses/projects/mindctl.

 Website:                  https://stormsoftware.com
 Repository:               https://github.com/storm-software/mindctl
 Documentation:            https://docs.stormsoftware.com/projects/mindctl
 Contact:                  https://stormsoftware.com/contact

 SPDX-License-Identifier:  Apache-2.0

 ------------------------------------------------------------------- */

import { XStack, YStack } from "@tamagui/stacks";
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState
} from "react";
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
import { Field } from "./components/ui/field";
import { Form } from "./components/ui/form";
import { HeadingText } from "./components/ui/heading-text";
import { PasswordInput } from "./components/ui/password-input";
import { Spinner } from "./components/ui/spinner";
import { Tabs } from "./components/ui/tabs";
import { ThemeToggler } from "./components/ui/theme-toggler";
import { createManagementClient, Unauthorized } from "./management";
import { Accounts, Config, Models } from "./Panes";
import { loadRouterUrl } from "./router";
import { ErrorAlert } from "./ui";
import { Usage } from "./Usage";

// The agent views are large, so they load when first opened.
const Threads = lazy(async () => import("./Threads"));

const TABS = {
  usage: "Usage",
  threads: "Threads",
  accounts: "Accounts",
  models: "Models",
  config: "Config"
};
type Tab = keyof typeof TABS;
// The hash is "#tab", "#threads/<id>" for one thread, or
// "#threads/<id>/<device>" for one on another machine.
const hashParts = () => location.hash.slice(1).split("/");
const currentTab = (): Tab => {
  const tab = hashParts()[0]!;

  return tab in TABS ? (tab as Tab) : "usage";
};

const openedThread = (): [thread: string, device: string] => {
  const [, thread = "", device = ""] = hashParts().map(decodeURIComponent);

  return [thread, device];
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
        gap="$4xl"
        paddingHorizontal="$7xl"
        paddingVertical="$2xl"
        borderBottomWidth={1}
        borderColor="$hairline">
        <BodyText size="lg" fontWeight="700">
          mindctl
        </BodyText>
        <XStack alignItems="center" gap="$2xl">
          <ThemeToggler size="sm" variant="ghost" />
          {api && (
            <Button variant="ghost" size="sm" onPress={() => signOut()}>
              <Button.Text>Sign out</Button.Text>
            </Button>
          )}
        </XStack>
      </XStack>
      <YStack
        render="main"
        padding="$7xl"
        gap="$4xl"
        width="100%"
        maxWidth={1600}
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
  const [[threadId, deviceId], setThread] = useState(openedThread);
  useEffect(() => {
    const onHash = () => {
      const next = currentTab();
      setThread(openedThread);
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
      <Tabs.Content paddingTop="$4xl">
        <Tabs.Content.Item value="usage">
          <Usage api={api} />
        </Tabs.Content.Item>
        <Tabs.Content.Item value="threads">
          <Suspense fallback={<Spinner />}>
            <Threads api={api} threadId={threadId} deviceId={deviceId} />
          </Suspense>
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
  async function submit(candidate: string) {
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
    }
  }

  return (
    <Card
      cardStyle="none"
      cursor="default"
      maxWidth={420}
      width="100%"
      marginHorizontal="auto"
      marginTop="$9xl">
      <Form
        name="sign-in"
        initialValues={{ token: "" }}
        onSubmit={async ({ get, atoms }) =>
          submit(String(get(atoms.values).token).trim())
        }>
        <YStack gap="$4xl">
          <HeadingText level={1}>Sign in</HeadingText>
          {config && (
            <Button
              variant="primary"
              onPress={async () =>
                authorizationUrl(config, location).then(
                  url => location.assign(url),
                  (failed: Error) =>
                    setMessage(`Could not start sign-in: ${failed.message}`)
                )
              }>
              <Button.Text>Sign in with single sign-on</Button.Text>
            </Button>
          )}
          <Field name="token" required>
            <Field.Label variant="above">Management token</Field.Label>
            <PasswordInput showStrength={false} validateStrength={false}>
              <PasswordInput.TextBox>
                <PasswordInput.TextBox.Value autoComplete="current-password" />
              </PasswordInput.TextBox>
              <PasswordInput.Trigger />
            </PasswordInput>
            <Field.Details>
              The value of the environment variable named by
              management.token_env.
            </Field.Details>
          </Field>
          <Form.Submit asChild={true}>
            <Button type="submit" variant={config ? "outlined" : "primary"}>
              <Button.Text>Sign in</Button.Text>
            </Button>
          </Form.Submit>
          <ErrorAlert>{message}</ErrorAlert>
        </YStack>
      </Form>
    </Card>
  );
}
