<script module>
  /** Own drawings on a grid of 24, all with the same line. The text next to them says the same. */
  /** @type {Record<string, string>} */
  const shapes = {
    overview: 'M4 11.5 12 4l8 7.5M6 10v9.5h4.5V14h3v5.5H18V10',
    add: 'M12 5v14M5 12h14',
    jobs: 'M4 6.5h2M4 12h2M4 17.5h2M9.5 6.5H20M9.5 12H20M9.5 17.5H20',
    channels: 'M4 8h16v11.5H4zM8 3.5l4 4.5 4-4.5M10.5 11.5v4.5l3.5-2.25z',
    settings: 'M4 7h8M18 7h2M4 17h2M12 17h8M15 4.5v5M9 14.5v5',
    logout: 'M14 4.5H5.5v15H14M10 12h10M16.5 8.5 20 12l-3.5 3.5',
    good: 'M4.5 12.5 10 18 19.5 7',
    error: 'M12 3.5 21.5 20h-19zM12 9.5v5M12 17v.5',
    warning: 'M12 3a9 9 0 1 1 0 18 9 9 0 0 1 0-18M12 7.5v6M12 16v.5',
    info: 'M12 3a9 9 0 1 1 0 18 9 9 0 0 1 0-18M12 11v6M12 7.5V8',
    waiting: 'M12 3a9 9 0 1 1 0 18 9 9 0 0 1 0-18M12 7v5.5l3.5 2',
    download: 'M12 4v11M7 10.5l5 5 5-5M5 20h14',
    upload: 'M12 16V5M7 9.5l5-5 5 5M5 20h14',
    record: 'M12 3a9 9 0 1 1 0 18 9 9 0 0 1 0-18M12 8.5a3.5 3.5 0 1 1 0 7 3.5 3.5 0 0 1 0-7',
    check: 'M10.5 4a6.5 6.5 0 1 1 0 13 6.5 6.5 0 0 1 0-13M15.5 15.5 20.5 20.5',
    verify: 'M12 3l7.5 3v5.5c0 4.5-3 8-7.5 9.5-4.5-1.5-7.5-5-7.5-9.5V6zM8.5 12l2.5 2.5 4.5-5',
    skipped: 'M5 6l7 6-7 6zM13 6l6 6-6 6M20 6v12',
    cancelled: 'M6 6l12 12M18 6 6 18',
    paused: 'M8.5 5.5v13M15.5 5.5v13',
    external: 'M10 5H5v14h14v-5M13.5 4.5h6v6M19 5l-8.5 8.5',
    copy: 'M9 8.5h11V20H9zM5.5 15.5H4V4h11.5v1.5',
    show: 'M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12M12 9.250a2.75 2.75 0 1 1 0 5.5 2.75 2.75 0 0 1 0-5.5',
    hide: 'M4 4l16 16M9.5 6A9 9 0 0 1 12 5.5c6 0 9.5 6.5 9.5 6.5a17 17 0 0 1-3 3.7M6.5 7.7A17 17 0 0 0 2.5 12s3.5 6.5 9.5 6.5a9 9 0 0 0 4-1M10 10a2.75 2.75 0 0 0 4 4',
    back: 'M20 12H5M11 5.5 4.5 12l6.5 6.5'
  };
</script>

<script>
  /** @type {{name: string}} */
  let { name } = $props();
</script>

<svg viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d={shapes[name]} /></svg>

<style>
  svg {
    display: block;
    inline-size: 1.375rem;
    block-size: 1.375rem;
    flex: none;
    fill: none;
    stroke: currentcolor;
    stroke-width: 1.8;
    stroke-linecap: round;
    stroke-linejoin: round;
  }
</style>
