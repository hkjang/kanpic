import { useState } from 'react'
import { Download } from 'lucide-react'
import type { Sheet } from '../types'
import { useDialog } from '../lib/useDialog'
import './ExportDialog.css'

export type ExportFormat='xlsx'|'csv'
export type ExportChoice={format:ExportFormat;sheetIds:string[];filteredOnly:boolean}

/**
 * 무엇을 내려받을지 고른다. CSV 는 시트 하나만 담을 수 있으므로 같은 목록을
 * 하나만 고르는 단추로 바꾼다.
 */
export function ExportDialog({sheets,activeSheetId,initial,filterActive,onClose,onExport}:{
  sheets:Sheet[];activeSheetId:string;initial:{format:ExportFormat;sheetIds?:string[]};filterActive:boolean
  onClose:()=>void;onExport:(choice:ExportChoice)=>Promise<boolean>
}){
  const ordered=[...sheets].sort((left,right)=>left.position-right.position)
  const [format,setFormat]=useState<ExportFormat>(initial.format)
  const [checked,setChecked]=useState<Set<string>>(()=>new Set(initial.sheetIds??ordered.map(sheet=>sheet.id)))
  const [single,setSingle]=useState(initial.sheetIds?.[0]??activeSheetId)
  const [filteredOnly,setFilteredOnly]=useState(filterActive)
  const [pending,setPending]=useState(false)
  const dialog=useDialog<HTMLElement>(onClose)
  const chosen=format==='csv'?[single]:ordered.filter(sheet=>checked.has(sheet.id)).map(sheet=>sheet.id)
  const toggle=(id:string)=>setChecked(current=>{const next=new Set(current);if(!next.delete(id))next.add(id);return next})
  const submit=async()=>{
    setPending(true)
    try{if(await onExport({format,sheetIds:chosen,filteredOnly}))onClose()}finally{setPending(false)}
  }
  return <div className="modal-backdrop"><div className="modal export-modal" role="dialog" ref={dialog as React.RefObject<any>} aria-modal="true" aria-label="내려받기">
    <header><div><Download/><div><h2>내려받기</h2><p>파일 형식과 담을 시트를 고릅니다.</p></div></div><button aria-label="내려받기 닫기" onClick={onClose}>×</button></header>
    <div className="export-body">
      <fieldset><legend>형식</legend>
        <label><input type="radio" name="export-format" checked={format==='xlsx'} onChange={()=>setFormat('xlsx')}/> 엑셀 (XLSX)</label>
        <label><input type="radio" name="export-format" checked={format==='csv'} onChange={()=>setFormat('csv')}/> CSV (시트 하나)</label>
      </fieldset>
      <fieldset className="export-sheets"><legend>시트</legend>
        {format==='xlsx'&&ordered.length>1&&<div className="export-quick">
          <button type="button" onClick={()=>setChecked(new Set(ordered.map(sheet=>sheet.id)))}>전체 선택</button>
          <button type="button" onClick={()=>setChecked(new Set([activeSheetId]))}>현재 시트만</button>
        </div>}
        <div className="export-list">{ordered.map(sheet=><label key={sheet.id}>
          {format==='xlsx'
            ?<input type="checkbox" checked={checked.has(sheet.id)} onChange={()=>toggle(sheet.id)}/>
            :<input type="radio" name="export-sheet" checked={single===sheet.id} onChange={()=>setSingle(sheet.id)}/>}
          <span>{sheet.name}</span>{sheet.id===activeSheetId&&<em>현재</em>}{sheet.hidden&&<em>숨김</em>}
        </label>)}</div>
      </fieldset>
      <fieldset><legend>필터</legend>
        <label><input type="checkbox" checked={filteredOnly} onChange={event=>setFilteredOnly(event.target.checked)}/> 필터 결과만 담기</label>
        <p>내가 켜 둔 필터에 걸러진 행을 파일에서 뺍니다. 행이 빠진 시트의 수식은 지금 보이는 값으로 담깁니다.</p>
      </fieldset>
    </div>
    <div className="modal-actions"><span/><button className="secondary" onClick={onClose}>취소</button><button className="primary" disabled={pending||chosen.length===0} onClick={()=>void submit()}>{pending?'만드는 중…':'내려받기'}</button></div>
  </div></div>
}
