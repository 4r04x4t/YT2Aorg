<script>
  import JobRow from './JobRow.svelte';

  /** @type {{jobs: import('../api/types.js').Job[]}} */
  let { jobs } = $props();
</script>

<ul class="panel lines" role="list">
  {#each jobs as job (job.id)}<JobRow {job} />{/each}
</ul>

<style>
  ul {
    inline-size: 100%;
  }
</style>
