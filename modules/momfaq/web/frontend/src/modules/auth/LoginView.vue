<template>
  <main class="session-message">
    <h2>工作台会话已失效</h2>
    <p>请在 SMOM 助手工作台重新登录，然后打开 FAQ 知识库。</p>
    <button class="btn btn-primary" @click="retry">重新检查会话</button>
  </main>
</template>
<script setup lang="ts">
function retry() { window.location.replace('/') }
</script>
<style scoped>
.session-message { margin: 15vh auto; max-width: 460px; padding: 24px; text-align:center }
</style>
