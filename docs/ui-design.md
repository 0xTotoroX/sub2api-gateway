# Web Console Design Contract

This document is the stable design contract for the Sub2API Model Router console. The `emilkowalski` skills supply judgment during implementation and review; this file records the decisions that must survive across contributors, machines, and skill updates.

## Product feeling

The console should feel **calm, precise, and trustworthy**. It is an operational control surface, not a marketing page. Status and consequences take priority over decoration.

## Principles

1. **Purpose before polish.** Every element must help users understand health, configure CC Switch, publish routes, or inspect requests.
2. **Direct mapping.** Place Group controls on Group cards and model controls on model rows. A switch must visibly affect the object beside it.
3. **Predictable state.** Distinguish healthy, unavailable, disabled, updating, warning, and error states with text plus color; color alone is insufficient.
4. **Progressive detail.** Show current status and common actions first. Keep operational explanation nearby without overwhelming the primary path.
5. **Immediate feedback.** Press, copy, refresh, and toggle actions acknowledge input immediately and report completion or failure.
6. **Restraint.** Motion explains state changes. Decorative motion, gratuitous bounce, and continuously moving backgrounds do not belong here.
7. **Forgiveness.** Preserve previous provider/configuration paths, avoid destructive implicit actions, and make changes observable before downstream use.

## Visual system

The canonical tokens live in `gateway/web/styles.css` under `:root` and the dark color-scheme media query.

- Use the platform system font stack and let typography scale with user settings.
- Use spacing, weight, and contrast to establish hierarchy before adding borders.
- Use translucent material only to communicate elevation or persistent navigation.
- Keep controls familiar: blue for primary actions, green for enabled/healthy state, orange for warning, red for errors or destructive actions.
- Prefer semantic token reuse over one-off color, shadow, radius, or duration values.
- Preserve readable contrast when transparency, blur, or color-scheme preferences change.

## Motion system

- Buttons respond on press; controls do not wait for an animation before performing work.
- Prefer CSS transitions for interruptible hover, press, focus, and toggle state changes.
- Animate `transform` and `opacity` for movement whenever possible.
- Use short transitions for frequent actions. Longer spring-like motion is reserved for meaningful spatial changes.
- Entering surfaces should originate from the control or region that caused them when that relationship is visible.
- Loading indicators may loop only while work is actually in progress.
- Under `prefers-reduced-motion: reduce`, remove spatial travel, spring, shimmer, and pulse; preserve concise status feedback.

## Accessibility

- Native semantic elements come before ARIA reconstruction.
- Every interactive control needs an accessible name and visible keyboard focus.
- Minimum pointer target is approximately 44 by 44 CSS pixels where layout permits.
- Tables require headers; status changes require a live status region when users would otherwise miss them.
- Token values stay masked by default. Reveal and copy are separate, intentional actions.
- The page must remain usable at 200% zoom and on a 320 px-wide viewport.

## Project constraints

The console is embedded in the Go binary and currently uses native HTML, CSS, and JavaScript. Keep that architecture until a concrete feature justifies a build pipeline or runtime dependency. A library is valuable only when it removes more complexity than it introduces.

Presentation changes must preserve existing DOM IDs used by `gateway/web/app.js`, management endpoint contracts, Group/model publication behavior, and the Docker deployment path.

## Skill recipes

Use these prompts directly in Codex:

```text
$emil-design-eng Review the Group cards and implement the highest-impact polish fixes.

$apple-design Redesign the route health summary with stronger hierarchy, familiar controls, dark mode, and reduced-motion behavior.

$find-animation-opportunities Inspect gateway/web and identify only the interactions that genuinely benefit from motion.

$improve-animations quick Audit the current Web console motion and write prioritized implementation plans.

$review-animations Review the current gateway/web animation diff against the project design contract.

$animation-vocabulary What is the name for a list whose rows enter one after another with a slight delay?

$pick-ui-library Choose a library only if native HTML/CSS/JS is no longer sufficient for this interaction.
```

## Definition of done

A Web console change is complete only when:

1. the interaction works without motion;
2. visual and motion decisions match this contract;
3. accessibility preferences are respected;
4. existing management behavior is unchanged unless the task explicitly changes it;
5. automated tests and syntax checks pass;
6. the Docker image is rebuilt;
7. the live `/admin` page and `/health` endpoint are verified.
