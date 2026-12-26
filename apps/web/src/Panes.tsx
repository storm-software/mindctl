import { XStack, YStack } from "@tamagui/stacks";
import { useState } from "react";
import { BodyText } from "./components/ui/body-text";
import { Button } from "./components/ui/button";
import { CodeBlock } from "./components/ui/code-block";
import type { ManagementClient } from "./management";
import { refreshable, Unauthorized } from "./management";
import { DataTable, ErrorAlert, Provider, useLoad } from "./ui";
import { Section, Status } from "./Usage";
import { providerOrder } from "./usage";

export function Accounts({ api }: { api: ManagementClient }) {
  const { data, error, setError, reload } = useLoad(
    async () => {
      const [credentials, quota] = await Promise.all([
        api.credentials(),
        api.quota()
      ]);
      return {
        credentials,
        cooling: new Map(
          quota
            .filter(entry => entry.Cooling)
            .map(entry => [entry.ID, entry.Until])
        )
      };
    },
    "Could not load credentials",
    [api]
  );
  const [busy, setBusy] = useState("");
  const act = (label: string, key: string, run: () => Promise<void>) => (
    <Button
      size="sm"
      variant="outlined"
      disabled={busy === key}
      onPress={async () => {
        setBusy(key);
        try {
          await run();
          setError("");
        } catch (failed) {
          if (failed instanceof Unauthorized) return;
          setError(`${label} failed: ${(failed as Error).message}`);
        } finally {
          setBusy("");
        }
        await reload();
      }}>
      <Button.Text>{label}</Button.Text>
    </Button>
  );
  const order = providerOrder(
    null,
    data?.credentials.map(entry => entry.Provider)
  );

  return (
    <YStack gap="$4xl">
      <ErrorAlert>{error}</ErrorAlert>
      <Section title="Credentials">
        <DataTable
          columns={[
            ["Account"],
            ["Provider"],
            ["Kind"],
            ["Protocol"],
            ["Status"],
            ["Actions"]
          ]}
          rows={(data?.credentials ?? []).map(entry => {
            const until = data?.cooling.get(entry.ID);
            return [
              entry.ID,
              <Provider name={entry.Provider} order={order} />,
              entry.Kind,
              entry.Protocol || "—",
              !entry.Enabled ? (
                <Status tone="neutral">disabled</Status>
              ) : until ? (
                <Status tone="critical">{`cooling until ${new Date(until).toLocaleTimeString()}`}</Status>
              ) : (
                <Status tone="good">ready</Status>
              ),
              <XStack gap="$xl" flexWrap="wrap">
                {/* Configured credentials live in the YAML, not in auth files. */}
                {!entry.ID.startsWith("config:") &&
                  act(
                    entry.Enabled ? "Disable" : "Enable",
                    `${entry.ID}:toggle`,
                    () => api.setCredential(entry.ID, !entry.Enabled)
                  )}
                {refreshable(entry) &&
                  act("Refresh token", `${entry.ID}:refresh`, () =>
                    api.refreshCredential(entry.ID)
                  )}
                {until &&
                  act("Reset cooldown", `${entry.ID}:reset`, () =>
                    api.resetCooldown(entry.ID)
                  )}
              </XStack>
            ];
          })}
          empty={data ? "No credentials configured" : ""}
        />
      </Section>
    </YStack>
  );
}

export function Models({ api }: { api: ManagementClient }) {
  const { data, error } = useLoad(() => api.models(), "Could not load models", [
    api
  ]);
  const order = providerOrder(data ?? null);
  return (
    <YStack gap="$4xl">
      <ErrorAlert>{error}</ErrorAlert>
      <Section title="Model catalog">
        <DataTable
          columns={[["Model"], ["Provider"], ["Tier"]]}
          rows={(data ?? []).map(model => [
            model.ID,
            <Provider name={model.Provider} order={order} />,
            model.Tier
          ])}
          empty={data ? "No models configured" : ""}
        />
      </Section>
    </YStack>
  );
}

export function Config({ api }: { api: ManagementClient }) {
  const { data, error } = useLoad(() => api.config(), "Could not load config", [
    api
  ]);
  return (
    <YStack gap="$4xl">
      <ErrorAlert>{error}</ErrorAlert>
      <Section title="Running configuration">
        <BodyText size="sm" color="$subtle">
          Secrets are referenced by environment variable name and never shown.
        </BodyText>
        {/* The title also names the block, which keyboard users can scroll. */}
        <CodeBlock title="Configuration YAML" margin={0}>
          <CodeBlock.Code lang="yaml">{data ?? ""}</CodeBlock.Code>
        </CodeBlock>
      </Section>
    </YStack>
  );
}
