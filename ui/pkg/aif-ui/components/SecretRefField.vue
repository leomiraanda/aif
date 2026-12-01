<script>
import SecretSelector from '@shell/components/form/SecretSelector';

// Rancher's SecretSelector always renders a ResourceLabeledSelect that looks up
// the `secret` schema, even in view mode, and throws "Unknown schema for type:
// secret" for users without Secret access (e.g. aif-viewer/aif-editor). This
// wrapper only renders the selector when that schema exists, and otherwise
// shows the configured reference as read-only text.
export default {
  name:         'SecretRefField',
  components:   { SecretSelector },
  inheritAttrs: false,

  props: {
    value:           { type: Object, default: undefined },
    secretNameLabel: { type: String, default: 'Secret Name' },
    keyNameLabel:    { type: String, default: 'Key' },
  },

  emits: ['update:value'],

  computed: {
    canReadSecrets() {
      try {
        const store = this.$store.getters['currentStore']();

        return !!this.$store.getters[`${ store }/schemaFor`]('secret', false, false);
      } catch {
        return false;
      }
    },

    ref() {
      return this.value?.valueFrom?.secretKeyRef || null;
    },
  },
};
</script>

<template>
  <SecretSelector
    v-if="canReadSecrets"
    v-bind="$attrs"
    :value="value"
    :secret-name-label="secretNameLabel"
    :key-name-label="keyNameLabel"
    @update:value="$emit('update:value', $event)"
  />
  <div
    v-else
    data-testid="secret-ref-readonly"
    class="secret-ref-readonly"
  >
    <span class="text-label">{{ secretNameLabel }}:</span>
    <span class="ml-5">{{ ref?.name || '—' }}</span>
    <template v-if="ref?.key">
      <span class="text-label ml-20">{{ keyNameLabel }}:</span>
      <span class="ml-5">{{ ref.key }}</span>
    </template>
  </div>
</template>
