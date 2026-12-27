"use client";

import { AlertDialog } from "../alert-dialog";
import { ActionButtons } from "../button";
import { isWeb } from "@tamagui/core";
import { useState } from "react";
import { Linking } from "react-native";

/**
 * Downloads a file from script, as an `<a download>` click would. On native
 * the system opens it.
 */
export const downloadFile = (uri: string, name?: string) => {
  if (!isWeb) {
    Linking.openURL(uri).catch(() => {});

    return;
  }

  const link = document.createElement("a");
  link.href = uri;
  link.download = name ?? "";
  link.click();
};

/**
 * Asks before an `unsafe` file is opened or downloaded.
 *
 * @remarks
 * `confirm(action)` runs `action` straight away for a safe file, and only
 * once a `warning` `AlertDialog` is confirmed for an unsafe one. Render
 * `dialog` alongside the component.
 */
export const useUnsafeFileConfirmation = (unsafe = false) => {
  const [pending, setPending] = useState<() => void>();

  return {
    confirm: (action: () => void) => {
      if (unsafe) {
        setPending(() => action);
      } else {
        action();
      }
    },
    dialog: unsafe ? (
      <AlertDialog
        theme="warning"
        open={Boolean(pending)}
        onOpenChange={(next: boolean) => !next && setPending(undefined)}>
        <AlertDialog.Container maxWidth={480}>
          <AlertDialog.Container.Icon />
          <AlertDialog.Container.Content>
            <AlertDialog.Container.Content.Heading>
              Potentially unsafe file
            </AlertDialog.Container.Content.Heading>
            <AlertDialog.Container.Content.Body>
              This file potentially may be unsafe. Please ensure you trust its
              source before continuing.
            </AlertDialog.Container.Content.Body>
            <ActionButtons gap="xl" marginTop="xl">
              <ActionButtons.Secondary>
                <AlertDialog.Container.Close>
                  <AlertDialog.Container.Close.Text>
                    Cancel
                  </AlertDialog.Container.Close.Text>
                </AlertDialog.Container.Close>
              </ActionButtons.Secondary>
              <ActionButtons.Primary>
                <AlertDialog.Container.Action
                  onPress={() => {
                    setPending(undefined);
                    pending?.();
                  }}>
                  <AlertDialog.Container.Action.Text>
                    Continue
                  </AlertDialog.Container.Action.Text>
                </AlertDialog.Container.Action>
              </ActionButtons.Primary>
            </ActionButtons>
          </AlertDialog.Container.Content>
        </AlertDialog.Container>
      </AlertDialog>
    ) : null
  };
};
