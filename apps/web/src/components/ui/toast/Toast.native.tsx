"use client";

// Native Toaster: the web one renders DOM (a `<style>` sheet, `div`s and
// pointer handlers), which React Native can't. Same `toast` store and props;
// a plain stack of cards, tap to dismiss.
// ponytail: no enter/exit springs, swipe or pause-on-touch yet; add them with
// the store's `springs` if the native app needs more than notices.
import { BodyText } from "../body-text";
import { Button } from "../button";
import { Theme, View } from "@tamagui/core";
import { useEffect, useSyncExternalStore } from "react";
import { Pressable, StyleSheet } from "react-native";
import type { ToasterProps } from "./Toast";
import { toast } from "./store";

export type { ToasterProps } from "./Toast";

export const Toaster = ({ position, theme, labels }: ToasterProps) => {
  const state = useSyncExternalStore(
    toast.subscribe,
    toast.getState,
    toast.getState
  );

  useEffect(
    () => toast.configure({ position, ...(theme !== undefined && { theme }) }),
    [position, theme]
  );

  const region = labels?.region;
  const dismiss = labels?.dismiss;
  useEffect(
    () => toast.configure({ labels: { region, dismiss } }),
    [region, dismiss]
  );

  const shown = state.toasts.filter(
    item => item.phase === "enter" || item.phase === "open"
  );
  if (shown.length === 0) {
    return null;
  }

  const top = state.position.startsWith("top");

  const stack = (
    <View
      pointerEvents="box-none"
      style={[styles.stack, top ? styles.top : styles.bottom]}
      gap="sm">
      {shown.map(item => (
        <Pressable
          key={item.id}
          accessibilityRole={item.type === "error" ? "alert" : "summary"}
          accessibilityLiveRegion={
            item.type === "error" ? "assertive" : "polite"
          }
          accessibilityHint={state.labels.dismiss}
          onPress={() => toast.close(item.id)}>
          <View
            backgroundColor="elevated"
            borderColor="hairline"
            borderWidth={1}
            borderRadius="card"
            padding="3xl"
            gap="xs">
            <BodyText fontWeight="600">
              {item.count > 1 ? `${item.title} ×${item.count}` : item.title}
            </BodyText>
            {item.description ? (
              <BodyText>{item.description}</BodyText>
            ) : null}
            {item.action ? (
              <Button
                size="sm"
                alignSelf="flex-start"
                onPress={() => toast.act(item.id)}>
                <Button.Text>{item.action.label}</Button.Text>
              </Button>
            ) : null}
          </View>
        </Pressable>
      ))}
    </View>
  );

  return state.theme ? <Theme name={state.theme}>{stack}</Theme> : stack;
};

const styles = StyleSheet.create({
  stack: { position: "absolute", left: 16, right: 16 },
  top: { top: 56 },
  bottom: { bottom: 32 }
});
