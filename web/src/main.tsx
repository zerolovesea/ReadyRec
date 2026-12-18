if (document.documentElement.dataset.studio === 'v3') {
  void import('./studio/start')
} else {
  void import('./legacy')
}
