import { expect, test, type APIRequestContext, type Page } from '@playwright/test'

test.use({permissions:['clipboard-read','clipboard-write']})

const DATA_ROWS=300

// 서울은 여섯 줄에 하나. 걸러진 표가 화면보다 훨씬 긴 원본에 흩어져 있어야
// 아직 읽지 않은 행까지 복사되는지 볼 수 있다.
const seed=async(request:APIRequestContext)=>{
  const stamp=`${Date.now()}-${Math.random()}`
  const workbook=await request.post('/api/v1/workbooks',{data:{title:`필터 복사 ${stamp}`}}).then(response=>response.json())
  const sheet=workbook.sheets[0].id as string
  const cells=[{row:1,column:1,value:'지역' as unknown},{row:1,column:2,value:'금액' as unknown}]
  for(let row=2;row<=DATA_ROWS+1;row+=1)cells.push({row,column:1,value:row%6===2?'서울':'부산'},{row,column:2,value:row})
  const seeded=await request.patch(`/api/v1/sheets/${sheet}/cells:batch`,{data:{base_version:workbook.version,idempotency_key:`seed-${stamp}`,cells}})
  expect(seeded.ok(),await seeded.text()).toBe(true)
  const second=await request.post(`/api/v1/workbooks/${workbook.id}/sheets`,{data:{name:'비고'}})
  expect(second.ok()).toBe(true)
  await request.post(`/api/v1/sheets/${sheet}/filter-views`,{data:{name:'서울',range:`A1:B${DATA_ROWS+1}`,header_rows:1,active:true,
    criteria:[{column:1,operator:'values',values:['서울']}],idempotency_key:`filter-${stamp}`}})
  return {workbook,sheet}
}
const kept=Array.from({length:DATA_ROWS},(_,index)=>index+2).filter(row=>row%6===2)

const openFiltered=async(page:Page,id:string)=>{
  await page.goto(`/workbooks/${id}`)
  await expect(page.locator('.sheet-status')).toContainText(`필터 ${kept.length}행`)
}
const selectRange=async(page:Page,range:string)=>{
  await page.getByRole('combobox',{name:'이름 상자'}).fill(range)
  await page.getByRole('combobox',{name:'이름 상자'}).press('Enter')
}
const clipboard=(page:Page)=>page.evaluate(()=>navigator.clipboard.readText())

test('copying a filtered table takes the rows on screen and nothing hidden', async ({ page, request }) => {
  const {workbook}=await seed(request)
  await openFiltered(page,workbook.id)
  const expected=['지역\t금액',...kept.map(row=>`서울\t${row}`)].join('\n')
  await selectRange(page,`A1:B${DATA_ROWS+1}`)
  // 미리 읽기를 기다리지 않고 바로 눌러도 빠진 칸 없이 담긴다.
  await page.keyboard.press('Control+c')
  await expect.poll(()=>clipboard(page)).toBe(expected)
  // 다 읽은 뒤의 복사도 같다.
  await page.evaluate(()=>navigator.clipboard.writeText(''))
  await page.waitForTimeout(600)
  await page.keyboard.press('Control+c')
  await expect.poll(()=>clipboard(page)).toBe(expected)
  await request.delete(`/api/v1/workbooks/${workbook.id}`)
})

test('cutting a filtered table leaves the hidden rows alone', async ({ page, request }) => {
  const {workbook,sheet}=await seed(request)
  await openFiltered(page,workbook.id)
  await selectRange(page,'B2:B14')
  await page.waitForTimeout(400)
  await page.keyboard.press('Control+x')
  const values=async()=>(await request.get(`/api/v1/sheets/${sheet}/ranges/B2:B14`).then(response=>response.json())).items.filter((cell:{value?:unknown})=>cell.value!=null).map((cell:{value:unknown})=>cell.value)
  await expect.poll(values).toEqual([3,4,5,6,7,9,10,11,12,13])
  expect(await clipboard(page)).toBe('2\n8\n14')
  await request.delete(`/api/v1/workbooks/${workbook.id}`)
})

test('the export dialog downloads the chosen sheet with only the filtered rows', async ({ page, request }) => {
  const {workbook}=await seed(request)
  await openFiltered(page,workbook.id)
  await page.getByRole('button',{name:'XLSX 내보내기'}).click()
  const dialog=page.getByRole('dialog',{name:'내려받기'})
  await expect(dialog.getByLabel('필터 결과만 담기')).toBeChecked()
  await expect(dialog.getByRole('checkbox',{name:/비고/})).toBeChecked()
  await dialog.getByRole('button',{name:'현재 시트만'}).click()
  await expect(dialog.getByRole('checkbox',{name:/비고/})).not.toBeChecked()
  const waiting=page.waitForEvent('download')
  await dialog.getByRole('button',{name:'내려받기',exact:true}).click()
  const download=await waiting
  expect(download.suggestedFilename()).toMatch(/\.xlsx$/)
  await expect(dialog).toHaveCount(0)

  // 파일을 도로 읽혀 무엇이 담겼는지 본다.
  const {readFile}=await import('node:fs/promises')
  const preview=await request.post('/api/v1/imports:preview',{multipart:{file:{name:'out.xlsx',mimeType:'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',buffer:await readFile((await download.path())!)}}}).then(response=>response.json())
  expect(preview.sheets).toHaveLength(1)
  expect(preview.sheets[0].rows).toBe(kept.length+1)
  await request.delete(`/api/v1/workbooks/${workbook.id}`)
})

// 복사와 같은 까닭이다. 보이지 않는 행이 바뀌면 필터를 푼 뒤에야 알게 된다.
test('filling, formatting and summing a filtered selection leave hidden rows out', async ({ page, request }) => {
  const {workbook,sheet}=await seed(request)
  await openFiltered(page,workbook.id)
  const read=async()=>(await request.get(`/api/v1/sheets/${sheet}/ranges/B2:B14`).then(response=>response.json())).items as Array<{row:number;value?:unknown;style?:Record<string,unknown>}>
  await selectRange(page,'B2:B14')
  await expect(page.getByRole('button',{name:'선택 범위 요약'})).toContainText('24')
  await page.keyboard.press('Control+b')
  await expect.poll(async()=>(await read()).filter(cell=>cell.style?.bold===true).map(cell=>cell.row)).toEqual([2,8,14])
  await page.keyboard.press('Control+d')
  await expect.poll(async()=>(await read()).map(cell=>cell.value)).toEqual([2,3,4,5,6,7,2,9,10,11,12,13,2])
  await request.delete(`/api/v1/workbooks/${workbook.id}`)
})
