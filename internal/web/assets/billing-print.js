const printButton=document.querySelector('#print');
async function printDocuments(){await document.fonts.load('12px BillSans');await document.fonts.ready;window.print()}
printButton.addEventListener('click',printDocuments);
window.addEventListener('load',printDocuments);
