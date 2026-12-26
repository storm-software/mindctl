const DAY = 24 * 60 * 60_000;

const startOfDay = (date: Date) =>
  new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime();

/**
 * A short label for when something happened, as an inbox shows it: `Now`
 * under a minute ago, the time (`9:41`) today, `Yesterday`, the weekday
 * (`Mon`) within the last week, and the date (`Dec 6`) before that.
 */
export const formatApprovalTime = (date: Date, now = new Date()) => {
  if (Math.abs(now.getTime() - date.getTime()) < 60_000) return "Now";

  // Rounded, so a daylight saving change doesn't make a day 23 or 25 hours.
  const days = Math.round((startOfDay(now) - startOfDay(date)) / DAY);
  if (days === 0) {
    return date.toLocaleTimeString(undefined, {
      hour: "numeric",
      minute: "2-digit"
    });
  }
  if (days === 1) return "Yesterday";
  if (days > 1 && days < 7) {
    return date.toLocaleDateString(undefined, { weekday: "short" });
  }

  return date.toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    ...(date.getFullYear() === now.getFullYear() ? {} : { year: "numeric" })
  });
};

/** The full date and time, such as `Dec 18, 2026, 9:41 AM`, for details. */
export const formatApprovalDateTime = (date: Date) =>
  date.toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    year: "numeric",
    hour: "numeric",
    minute: "2-digit"
  });
