/**
 * DEMO DATA — fictional restaurants, dishes and prices for UI development.
 * Nothing here comes from the MealMate database. Every record carries
 * `demo: true` and the UI labels it as demo data.
 *
 * A few records intentionally miss values (price, area, hours, variant name)
 * so empty and unknown states can be designed and tested.
 */
import type { CampusScope, Dish, DishVariant, Restaurant } from '../../contracts/domain.ts'

interface RawRestaurant {
  id: string
  name: string
  area: string | null
  address: string | null
  categories: string[]
  openingStatus: Restaurant['openingStatus']
  hours: string | null
  description: string | null
  campus: CampusScope
}

const RESTAURANTS: RawRestaurant[] = [
  { id: 'r-noodle', name: '面面俱到 · 手工面', area: '北区食堂 1F', address: '北区食堂一层东侧 3 号窗口', categories: ['面食', '汤面'], openingStatus: 'open', hours: '07:00–20:30', description: '现拉面和浇头面，汤底每天现熬。', campus: 'on_campus' },
  { id: 'r-rice', name: '一碗好饭', area: '北区食堂 2F', address: '北区食堂二层中庭', categories: ['盖饭', '家常菜'], openingStatus: 'open', hours: '10:30–20:00', description: '快出餐的盖饭和两荤一素套餐。', campus: 'on_campus' },
  { id: 'r-sichuan', name: '蜀味小馆', area: '南区餐厅', address: '南区餐厅一层西侧', categories: ['川菜', '盖饭'], openingStatus: 'open', hours: '11:00–21:00', description: '偏辣的川味小炒，辣度可备注。', campus: 'on_campus' },
  { id: 'r-cantonese', name: '粤式烧腊茶餐', area: '南区餐厅', address: '南区餐厅二层', categories: ['粤菜', '烧腊', '饮品'], openingStatus: 'closed', hours: '10:30–14:00, 16:30–20:00', description: '烧腊饭、云吞面和港式奶茶。', campus: 'on_campus' },
  { id: 'r-light', name: '轻食实验室', area: '学生中心 B1', address: '学生中心负一层咖啡区旁', categories: ['轻食', '沙拉', '饮品'], openingStatus: 'open', hours: '08:00–19:00', description: '沙拉碗、全麦卷和低糖饮品。', campus: 'on_campus' },
  { id: 'r-dumpling', name: '北方饺子馆', area: '宿舍区便利街', address: '宿舍区便利街 12 号', categories: ['饺子', '面食'], openingStatus: 'open', hours: '10:00–22:30', description: '现包水饺和锅贴，夜宵时段营业。', campus: 'on_campus' },
  { id: 'r-veg', name: '素心小厨', area: '北区食堂 2F', address: null, categories: ['素食', '家常菜'], openingStatus: 'unknown', hours: null, description: null, campus: 'on_campus' },
  { id: 'r-bbq', name: '夜猫烧烤', area: null, address: null, categories: ['烧烤', '夜宵'], openingStatus: 'unknown', hours: null, description: '营业信息尚未收录。', campus: 'unknown' },
]

interface RawDish {
  id: string
  restaurantId: string
  name: string
  category: string
  tags: string[]
  description: string | null
  /** [variant name, price, available] */
  variants: Array<[string | null, number | null, boolean?]>
}

const DISHES: RawDish[] = [
  { id: 'd-beef-noodle', restaurantId: 'r-noodle', name: '红烧牛肉面', category: '汤面', tags: ['牛肉', '汤面', '微辣'], description: '大块牛腱，清汤红油可选。', variants: [['小份', 16], ['大份', 19]] },
  { id: 'd-tomato-noodle', restaurantId: 'r-noodle', name: '番茄鸡蛋面', category: '汤面', tags: ['清淡', '汤面', '鸡蛋'], description: '番茄现炒，汤偏酸甜。', variants: [['标准', 13]] },
  { id: 'd-zhajiang', restaurantId: 'r-noodle', name: '老北京炸酱面', category: '面食', tags: ['拌面', '猪肉'], description: null, variants: [['标准', 15]] },
  { id: 'd-cold-noodle', restaurantId: 'r-noodle', name: '麻酱凉面', category: '面食', tags: ['凉面', '素'], description: '夏季供应。', variants: [['标准', 12, false]] },
  { id: 'd-chicken-rice', restaurantId: 'r-rice', name: '黄焖鸡米饭', category: '盖饭', tags: ['鸡肉', '米饭', '咸鲜'], description: '可加土豆或香菇。', variants: [['标准', 18], ['加大', 22]] },
  { id: 'd-pork-rice', restaurantId: 'r-rice', name: '梅菜扣肉饭', category: '盖饭', tags: ['猪肉', '米饭'], description: null, variants: [['标准', 17]] },
  { id: 'd-combo', restaurantId: 'r-rice', name: '两荤一素套餐', category: '家常菜', tags: ['米饭', '套餐'], description: '每日菜品不同，以窗口为准。', variants: [[null, 15]] },
  { id: 'd-egg-rice', restaurantId: 'r-rice', name: '番茄炒蛋盖饭', category: '盖饭', tags: ['清淡', '米饭', '鸡蛋', '素'], description: null, variants: [['标准', 12]] },
  { id: 'd-mapo', restaurantId: 'r-sichuan', name: '麻婆豆腐饭', category: '盖饭', tags: ['辣', '豆腐', '米饭'], description: '花椒味重。', variants: [['标准', 14]] },
  { id: 'd-kungpao', restaurantId: 'r-sichuan', name: '宫保鸡丁饭', category: '盖饭', tags: ['微辣', '鸡肉', '米饭'], description: null, variants: [['标准', 18]] },
  { id: 'd-boiled-fish', restaurantId: 'r-sichuan', name: '水煮鱼片', category: '川菜', tags: ['辣', '鱼', '分享'], description: '两人份更合适。', variants: [['单人', 28], ['双人', 46]] },
  { id: 'd-twice-pork', restaurantId: 'r-sichuan', name: '回锅肉', category: '川菜', tags: ['辣', '猪肉'], description: null, variants: [['标准', null]] },
  { id: 'd-char-siu', restaurantId: 'r-cantonese', name: '蜜汁叉烧饭', category: '烧腊', tags: ['猪肉', '米饭', '偏甜'], description: null, variants: [['单拼', 20], ['双拼', 25]] },
  { id: 'd-roast-goose', restaurantId: 'r-cantonese', name: '烧鹅饭', category: '烧腊', tags: ['鹅肉', '米饭'], description: '当日限量。', variants: [['标准', 26]] },
  { id: 'd-wonton', restaurantId: 'r-cantonese', name: '鲜虾云吞面', category: '粤菜', tags: ['清淡', '汤面', '虾'], description: null, variants: [['标准', 18]] },
  { id: 'd-milk-tea', restaurantId: 'r-cantonese', name: '港式丝袜奶茶', category: '饮品', tags: ['饮品'], description: null, variants: [['热', 9], ['冻', 10]] },
  { id: 'd-salad-bowl', restaurantId: 'r-light', name: '鸡胸藜麦沙拉碗', category: '沙拉', tags: ['轻食', '鸡肉', '清淡', '高蛋白'], description: '油醋汁单独装。', variants: [['标准', 24]] },
  { id: 'd-wrap', restaurantId: 'r-light', name: '牛油果全麦卷', category: '轻食', tags: ['轻食', '素'], description: null, variants: [['标准', 19]] },
  { id: 'd-yogurt', restaurantId: 'r-light', name: '希腊酸奶杯', category: '饮品', tags: ['轻食', '甜品'], description: null, variants: [['标准', 12]] },
  { id: 'd-soup', restaurantId: 'r-light', name: '南瓜浓汤', category: '轻食', tags: ['清淡', '素', '汤'], description: null, variants: [['标准', null]] },
  { id: 'd-pork-dumpling', restaurantId: 'r-dumpling', name: '猪肉白菜水饺', category: '饺子', tags: ['猪肉', '饺子'], description: '现包现煮。', variants: [['12 只', 14], ['20 只', 21]] },
  { id: 'd-veg-dumpling', restaurantId: 'r-dumpling', name: '三鲜素饺', category: '饺子', tags: ['素', '饺子', '清淡'], description: null, variants: [['12 只', 13]] },
  { id: 'd-potsticker', restaurantId: 'r-dumpling', name: '牛肉锅贴', category: '饺子', tags: ['牛肉', '煎'], description: null, variants: [['8 只', 16]] },
  { id: 'd-hot-sour', restaurantId: 'r-dumpling', name: '酸辣汤', category: '面食', tags: ['酸辣', '汤'], description: null, variants: [[null, 6]] },
  { id: 'd-mushroom', restaurantId: 'r-veg', name: '香菇青菜饭', category: '素食', tags: ['素', '清淡', '米饭'], description: null, variants: [['标准', 13]] },
  { id: 'd-tofu-pot', restaurantId: 'r-veg', name: '家常豆腐煲', category: '家常菜', tags: ['素', '豆腐'], description: null, variants: [['标准', 16]] },
  { id: 'd-skewers', restaurantId: 'r-bbq', name: '烤串拼盘', category: '烧烤', tags: ['烧烤', '辣', '分享'], description: '具体串数未收录。', variants: [[null, null]] },
]

function dishPrices(raw: RawDish): number[] {
  return raw.variants.map(([, price]) => price).filter((p): p is number => p !== null)
}

export const DEMO_RESTAURANTS: Restaurant[] = RESTAURANTS.map((r) => {
  const dishes = DISHES.filter(d => d.restaurantId === r.id)
  const prices = dishes.flatMap(dishPrices)
  return {
    ...r,
    demo: true,
    dishCount: dishes.length,
    priceRange: prices.length ? { min: Math.min(...prices), max: Math.max(...prices) } : null,
  }
})

const restaurantById = new Map(DEMO_RESTAURANTS.map(r => [r.id, r]))

export const DEMO_DISHES: Dish[] = DISHES.map((d) => {
  const restaurant = restaurantById.get(d.restaurantId)
  const variants: DishVariant[] = d.variants.map(([name, priceYuan, available = true], i) => ({
    id: `${d.id}-v${i + 1}`,
    name,
    priceYuan,
    available,
  }))
  return {
    id: d.id,
    name: d.name,
    restaurantId: d.restaurantId,
    restaurantName: restaurant?.name ?? null,
    area: restaurant?.area ?? null,
    category: d.category,
    imageUrl: null,
    tags: d.tags,
    description: d.description,
    variants,
    demo: true,
  }
})

export const DEMO_ACCOUNT = { username: 'demo', displayName: '演示用户' }
