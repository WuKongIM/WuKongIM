

<script setup lang="ts">
import { t } from '../i18n'
import { computed } from 'vue'


const props = defineProps<{
    message: any
}>()

const order = computed(() => props.message.content)

</script>

<template>
    <div class="order">
        <div class="orderNo">{{ t('orderNumber', { number: order.orderNo }) }}</div>
        <div class="orderMiddle">
            <div class="orderImg">
                <img :src="order.imgUrl" alt="" style="width: 40px;height: 40px;">
            </div>
            <div class="orderMiddleRight">
                    <div class="orderTitle">
                        {{order.title}}
                    </div>
                    <div class="orderPriceBox">
                        <div class="orderPrice">${{order.price}}</div>
                        <div class="orderNum">{{ t('orderQuantity', { count: order.num }) }}</div>
                    </div>
            </div>
        </div>
    </div>
</template>

<style scoped>
.order {
    min-width: 0;
    max-width: 100%;
}

.orderNo {
    display: flex;
    font-size: 12px;
    overflow-wrap: anywhere;
}

.orderImg {
    flex-shrink: 0;
}

.orderImg img{
    width: 40px;
    height: 40px;
    border-radius: 4px;
    background-size: cover;
}

.orderMiddle {
    display: flex;
    align-items: center;
    margin-top: 2px;
}

.orderMiddleRight {
    min-width: 0;
    flex: 1;
    margin-left: 8px;
}

.orderPriceBox {
    display: flex;
    flex-wrap: wrap;
    justify-content: space-between;
    gap: 4px 12px;
}

.orderTitle {
    font-size: 14px;
    overflow-wrap: break-word;
}

.orderPrice {
    font-size: 12px;
}

.orderNum {
    font-size: 12px;
}


</style>
