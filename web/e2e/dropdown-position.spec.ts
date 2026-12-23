import { expect, test, type APIRequestContext, type Page } from '@playwright/test'

const ROW=27,COLUMN=108

const seed=async(request:APIRequestContext,range:string,rows=200)=>{
  const stamp=`${Date.now()}-${Math.random()}`
  const workbook=await request.post('/api/v1/workbooks',{data:{title:`드롭다운 위치 ${stamp}`}}).then(response=>response.json())
  const sheet=workbook.sheets[0].id
  await request.patch(`/api/v1/sheets/${sheet}/cells:batch`,{data:{base_version:workbook.version,idempotency_key:`seed-${stamp}`,
    cells:Array.from({length:rows},(_,index)=>({row:index+1,column:1,value:`행 ${index+1}`}))}})
  const rule=await request.post(`/api/v1/sheets/${sheet}/data-validations`,{data:{idempotency_key:`rule-${stamp}`,range,rule_type:'list',
    options:[{value:'대기'},{value:'진행'},{value:'완료'}],show_dropdown:true,allow_blank:true,reject_input:true}})
  expect(rule.ok(),await rule.text()).toBe(true)
  return {workbook,sheet}
}

const open=async(page:Page,id:string)=>{
  await page.goto(`/workbooks/${id}`)
  await page.waitForSelector('.grid-canvas')
  await page.waitForLoadState('networkidle')
}

const scrollGrid=async(page:Page,left:number,top:number)=>{
  await page.locator('#kanpic-grid').evaluate((element,to)=>element.scrollTo(to.left,to.top),{left,top})
  await expect.poll(()=>page.locator('#kanpic-grid').evaluate(element=>element.scrollTop)).toBe(top)
  await page.waitForTimeout(200)
}

// 화살표와 목록은 스크롤을 뺀 화면 좌표로 놓는데, 정작 스크롤되는 상자 안에
// 들어 있어 내려간 만큼 한 번 더 밀려 올라갔다.
test('the dropdown opens at the cell that was clicked, also after scrolling', async ({ page, request }) => {
  const {workbook,sheet}=await seed(request,'C1:C200')
  await open(page,workbook.id)
  await scrollGrid(page,0,ROW*50)
  const canvas=(await page.locator('.grid-canvas').boundingBox())!
  const cell={x:canvas.x+46+COLUMN*2,y:canvas.y+26+ROW*5}
  // C56 의 가운데를 눌러 고른다.
  await page.mouse.click(cell.x+30,cell.y+ROW/2)
  const trigger=page.getByRole('button',{name:'C56 드롭다운 열기'})
  await expect(trigger).toBeVisible()
  const arrow=(await trigger.boundingBox())!
  expect(Math.abs(arrow.y-cell.y)).toBeLessThan(3)
  expect(Math.abs(arrow.x+arrow.width-(cell.x+COLUMN))).toBeLessThan(3)

  await trigger.click()
  const list=page.getByRole('listbox',{name:'C56 드롭다운'})
  const box=(await list.boundingBox())!
  expect(Math.abs(box.x-cell.x)).toBeLessThan(3)
  expect(Math.abs(box.y-(cell.y+ROW))).toBeLessThan(3)
  await list.getByRole('option',{name:'드롭다운 값 진행'}).click()
  await expect.poll(async()=>(await request.get(`/api/v1/sheets/${sheet}/ranges/C56:C56`).then(response=>response.json())).items[0]?.value).toBe('진행')
  await request.delete(`/api/v1/workbooks/${workbook.id}`)
})

// 고르지 않은 셀에도 ▼ 는 그려져 있다. 한 번 누르면 그 자리에서 펼쳐져야 한다.
test('one click on the painted arrow opens the list, and the list stays on screen', async ({ page, request }) => {
  const {workbook,sheet}=await seed(request,'C1:C200')
  await open(page,workbook.id)
  await scrollGrid(page,0,ROW*50)
  const canvas=(await page.locator('.grid-canvas').boundingBox())!
  const right=canvas.x+46+COLUMN*3
  await page.mouse.click(right-10,canvas.y+26+ROW*3+ROW/2)
  await expect(page.getByRole('listbox',{name:'C54 드롭다운'})).toBeVisible()
  // 다시 누르면 닫히고, 값은 그대로다.
  await page.mouse.click(right-10,canvas.y+26+ROW*3+ROW/2)
  await expect(page.locator('.cell-dropdown')).toHaveCount(0)
  await page.locator('.cell-dropdown-trigger').click()
  await page.keyboard.press('Escape')
  await expect(page.locator('.cell-dropdown')).toHaveCount(0)

  // 화면 맨 아래 줄에서는 위로 펼친다.
  const row=Math.floor((canvas.height-26)/ROW)-1
  await page.mouse.click(right-10,canvas.y+26+ROW*row+ROW/2)
  const list=(await page.locator('.cell-dropdown').boundingBox())!
  expect(Math.abs(list.y+list.height-(canvas.y+26+ROW*row))).toBeLessThan(3)
  expect((await request.get(`/api/v1/sheets/${sheet}/ranges/C1:C200`).then(response=>response.json())).items).toHaveLength(0)
  await request.delete(`/api/v1/workbooks/${workbook.id}`)
})

test('the editor and the arrow follow a scrolled sheet with frozen panes', async ({ page, request }) => {
  const {workbook,sheet}=await seed(request,'H1:H200')
  const layout=await request.patch(`/api/v1/sheets/${sheet}/layout:apply`,{data:{expected_revision:1,action:'freeze',frozen_rows:1,frozen_columns:1,idempotency_key:`freeze-${Date.now()}`,client_id:'e2e'}})
  expect(layout.ok(),await layout.text()).toBe(true)
  await open(page,workbook.id)
  await scrollGrid(page,COLUMN*3,ROW*40)
  const canvas=(await page.locator('.grid-canvas').boundingBox())!
  // 고정한 1열·1행 다음은 스크롤만큼 밀린다: H열은 화면의 다섯째 칸, 46행은 여섯째 줄.
  const cell={x:canvas.x+46+COLUMN*4,y:canvas.y+26+ROW*5}
  await page.mouse.click(cell.x+30,cell.y+ROW/2)
  const arrow=(await page.getByRole('button',{name:'H46 드롭다운 열기'}).boundingBox())!
  expect(Math.abs(arrow.y-cell.y)).toBeLessThan(3)
  expect(Math.abs(arrow.x+arrow.width-(cell.x+COLUMN))).toBeLessThan(3)
  // 같은 층에 있는 셀 편집기도 제자리에 열린다.
  await page.mouse.dblclick(cell.x-COLUMN+30,cell.y+ROW/2)
  const editor=(await page.getByLabel('G46 셀 입력').boundingBox())!
  expect(Math.abs(editor.y-cell.y)).toBeLessThan(3)
  expect(Math.abs(editor.x-(cell.x-COLUMN))).toBeLessThan(3)
  await request.delete(`/api/v1/workbooks/${workbook.id}`)
})
