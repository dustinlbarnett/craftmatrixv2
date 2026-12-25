// Shared components take every color, font, space and corner from the theme.
const themed = [
  "/color$/", "background", "fill", "stroke", "box-shadow",
  "font-size", "font-family", "font-weight",
  "/^(margin|padding|gap)/", "/radius$/",
];

export default {
  plugins: ["stylelint-declaration-strict-value"],
  rules: {
    "color-no-hex": true,
    "color-named": "never",
    "function-disallowed-list": ["rgb", "rgba", "hsl", "hsla", "oklch", "color-mix"],
    "scale-unlimited/declaration-strict-value": [
      themed,
      { ignoreValues: ["/^(0|auto|none|inherit|transparent|currentColor|0 auto|100%)$/"], expandShorthand: false },
    ],
  },
  overrides: [
    {
      files: ["src/theme/*.css"],
      rules: {
        "color-no-hex": null,
        "function-disallowed-list": null,
        "scale-unlimited/declaration-strict-value": null,
      },
    },
  ],
};
