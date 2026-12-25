import js from "@eslint/js";
import hooks from "eslint-plugin-react-hooks";
import tseslint from "typescript-eslint";

export default tseslint.config(
  { ignores: ["dist", "src/api/schema.d.ts", "test-results", "playwright-report"] },
  js.configs.recommended,
  ...tseslint.configs.recommended,
  hooks.configs.flat.recommended,
  {
    // Screens describe what they need, and shared components decide how it looks.
    // These rules keep every color, font and space out of the screens.
    files: ["src/features/**", "src/app/**"],
    rules: {
      "no-restricted-syntax": [
        "error",
        {
          selector: "JSXOpeningElement > JSXIdentifier[name=/^[a-z]/]",
          message: "Screens use shared components, not HTML elements. Add one to src/components if it is missing.",
        },
        {
          selector: "JSXAttribute[name.name=/^(className|style)$/]",
          message: "Screens cannot set styles. Give the shared component a prop that says what is meant.",
        },
      ],
      "no-restricted-imports": [
        "error",
        {
          patterns: [
            { group: ["*.css"], message: "Only shared components and themes have styles." },
            { group: ["@/components/*"], message: "Import from @/components." },
            { group: ["radix-ui", "lucide-react"], message: "Only shared components use these." },
          ],
        },
      ],
    },
  },
);
